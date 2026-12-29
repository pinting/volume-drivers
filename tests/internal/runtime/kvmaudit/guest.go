// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

//go:build linux

package kvmaudit

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	kvmGetAPIVersion       = 0xAE00
	kvmCreateVM            = 0xAE01
	kvmGetVCPUMmapSize     = 0xAE04
	kvmCreateVCPU          = 0xAE41
	kvmSetUserMemoryRegion = 0x4020AE46
	kvmRun                 = 0xAE80
	kvmGetRegs             = 0x8090AE81
	kvmSetRegs             = 0x4090AE82
	kvmGetSregs            = 0x8138AE83
	kvmSetSregs            = 0x4138AE84

	exitIO  = 2
	exitHLT = 5

	sizeofRegs  = 144 // struct kvm_regs: 18 registers
	sizeofSregs = 312 // struct kvm_sregs
)

// testCode writes "OK" to port 0xE9: mov al,'O'; out 0xe9,al; mov al,'K'; out 0xe9,al; hlt
var testCode = []byte{0xb0, 0x4f, 0xe6, 0xe9, 0xb0, 0x4b, 0xe6, 0xe9, 0xf4}

var le = binary.LittleEndian

// testVM is a VM with one CPU and 4 KiB of memory.
type testVM struct {
	kvm     int
	vm      int
	vcpu    int
	memory  []byte
	run     []byte // struct kvm_run
	cleanup []func()
}

// RunGuest creates a VM with 4 KiB of memory and runs real-mode code that writes "OK" to port 0xE9
// and then halts. It returns what was written, and whether the VM has halted.
func RunGuest() (string, bool, error) {
	t := &testVM{}

	defer t.close()

	for _, step := range []func() error{t.open, t.addMemory, t.addProcessor, t.setSegments, t.setRegisters} {
		if err := step(); err != nil {
			return "", false, err
		}
	}

	return t.execute()
}

func (t *testVM) close() {
	for i := len(t.cleanup) - 1; i >= 0; i-- {
		t.cleanup[i]()
	}
}

func (t *testVM) open() error {
	kvm, err := syscall.Open("/dev/kvm", syscall.O_RDWR|syscall.O_CLOEXEC, 0)

	if err != nil {
		return err
	}

	t.kvm = kvm
	t.cleanup = append(t.cleanup, func() { syscall.Close(kvm) })

	if version, err := ioctl(kvm, kvmGetAPIVersion, 0); err != nil || version != 12 {
		return fmt.Errorf("KVM API version %d (%v), want 12", version, err)
	}

	vm, err := ioctl(kvm, kvmCreateVM, 0)

	if err != nil {
		return fmt.Errorf("KVM_CREATE_VM: %w", err)
	}

	t.vm = vm
	t.cleanup = append(t.cleanup, func() { syscall.Close(vm) })

	return nil
}

func (t *testVM) addMemory() error {
	memory, err := t.mmap(-1, 4096, syscall.MAP_SHARED|syscall.MAP_ANONYMOUS)

	if err != nil {
		return err
	}

	copy(memory, testCode)

	region := make([]byte, 32) // struct kvm_userspace_memory_region

	le.PutUint64(region[16:], uint64(len(memory)))
	le.PutUint64(region[24:], uint64(bufferAddress(memory)))

	if _, err := ioctl(t.vm, kvmSetUserMemoryRegion, bufferAddress(region)); err != nil {
		return fmt.Errorf("KVM_SET_USER_MEMORY_REGION: %w", err)
	}

	t.memory = memory

	return nil
}

func (t *testVM) addProcessor() error {
	size, err := ioctl(t.kvm, kvmGetVCPUMmapSize, 0)

	if err != nil {
		return fmt.Errorf("KVM_GET_VCPU_MMAP_SIZE: %w", err)
	}

	vcpu, err := ioctl(t.vm, kvmCreateVCPU, 0)

	if err != nil {
		return fmt.Errorf("KVM_CREATE_VCPU: %w", err)
	}

	t.vcpu = vcpu
	t.cleanup = append(t.cleanup, func() { syscall.Close(vcpu) })
	t.run, err = t.mmap(vcpu, size, syscall.MAP_SHARED)

	return err
}

func (t *testVM) mmap(fd, size, flags int) ([]byte, error) {
	memory, err := syscall.Mmap(fd, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, flags)

	if err != nil {
		return nil, err
	}

	t.cleanup = append(t.cleanup, func() { _ = syscall.Munmap(memory) })

	return memory, nil
}

// setSegments makes the first segment, which is the code segment, start at address 0.
func (t *testVM) setSegments() error {
	registers := make([]byte, sizeofSregs)

	if _, err := ioctl(t.vcpu, kvmGetSregs, bufferAddress(registers)); err != nil {
		return fmt.Errorf("KVM_GET_SREGS: %w", err)
	}

	le.PutUint64(registers[0:], 0)      // base
	le.PutUint32(registers[8:], 0xffff) // limit
	le.PutUint16(registers[12:], 0)     // selector

	if _, err := ioctl(t.vcpu, kvmSetSregs, bufferAddress(registers)); err != nil {
		return fmt.Errorf("KVM_SET_SREGS: %w", err)
	}

	return nil
}

func (t *testVM) setRegisters() error {
	registers := make([]byte, sizeofRegs)

	if _, err := ioctl(t.vcpu, kvmGetRegs, bufferAddress(registers)); err != nil {
		return fmt.Errorf("KVM_GET_REGS: %w", err)
	}

	le.PutUint64(registers[16*8:], 0) // rip
	le.PutUint64(registers[17*8:], 2) // rflags, of which bit 1 is reserved and always set

	if _, err := ioctl(t.vcpu, kvmSetRegs, bufferAddress(registers)); err != nil {
		return fmt.Errorf("KVM_SET_REGS: %w", err)
	}

	return nil
}

func (t *testVM) execute() (string, bool, error) {
	var out strings.Builder

	for range 10 {
		if _, err := ioctl(t.vcpu, kvmRun, 0); err != nil {
			return out.String(), false, fmt.Errorf("KVM_RUN: %w", err)
		}

		switch reason := le.Uint32(t.run[8:]); reason {
		case exitIO:
			out.WriteString(t.readPort())
		case exitHLT:
			return out.String(), true, nil
		default:
			return out.String(), false, fmt.Errorf("unexpected KVM exit reason %d", reason)
		}
	}

	return out.String(), false, nil
}

// readPort returns what the guest has written to port 0xE9. This is in struct kvm_run.io, which has
// direction, size, port, count and data_offset.
func (t *testVM) readPort() string {
	direction, port, offset := t.run[32], le.Uint16(t.run[34:]), le.Uint64(t.run[40:])

	if direction != 1 || port != 0xe9 || offset >= uint64(len(t.run)) {
		return ""
	}

	return string(t.run[offset : offset+1])
}

func ioctl(fd int, request uintptr, arg uintptr) (int, error) {
	result, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), request, arg)

	if errno != 0 {
		return int(result), errno
	}

	return int(result), nil
}

func bufferAddress(buffer []byte) uintptr {
	return uintptr(unsafe.Pointer(&buffer[0]))
}
