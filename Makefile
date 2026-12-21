# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
#   make setup      Install Windows from $(ISO) into vm/, unattended (FORCE=1 reinstalls)
#
#   make start      Start the VM
#   make stop       Shut the VM down
#   make reset      Shut it down and throw its changes away
#
#   make build      Build the drivers into dist/, the guest tools and the test runner
#   make dist       Build, and zip dist/ and the source code (named after the commit)
#   make install    Build, and install the drivers in the VM (INSTALL_FLAGS)
#
#   make check      Run the host tests (FUZZ_SECONDS per fuzz target)
#   make test       Run the integration tests in the VM (TEST_FLAGS, TEST_WORK)
#   make test-loop  Run all of them in the background, round after round (tests/queue.txt, STATE.txt)
#
#   make clean      Remove build outputs and scratch test data

# Each recipe runs as one bash script. Recipes call make, not $(MAKE): make -n would run
# a whole script that mentions $(MAKE).
SHELL := bash
.SHELLFLAGS := -euo pipefail -c
.ONESHELL:
.SILENT:
.DEFAULT_GOAL := build

ISO ?= $(CURDIR)/windows.iso
TEST_FLAGS ?=
TEST_WORK ?= /tmp/volume-drivers
FUZZ_SECONDS ?= 20
INSTALL_FLAGS ?= --uid 1000
# Guest RAM and vCPUs. The L2 Argon2id slot at the LUKS2 maximum (4 GiB) is checked only when the
# guest has more than that. The I/O tests pass with 4 GiB as well.
VM_MEM ?= 8G
VM_CPUS ?= 6

VM := $(CURDIR)/vm
WLVM := $(CURDIR)/build/wlvm
PS := $(WLVM) ps

# QEMU: q35 with KVM, OVMF, a TPM 2.0 (swtpm), an xHCI controller and PCIe root ports for hot-plugged
# test disks, S3/S4; QMP on vm/qmp.sock; WinRM, RDP and VNC on 127.0.0.1 only. The system disk is an
# SSD to Windows (rotation_rate=1) with TRIM passed down (discard=unmap), so what the guest frees on C:
# is freed in the copy-on-write overlay on tmpfs too.
# $(call qemu,ARGS) starts swtpm and QEMU in the background. WL_START_PAUSED=1 starts the
# CPUs stopped (-S), so test disks can be plugged in before the firmware runs.
OVMF := -drive if=pflash,format=raw,unit=0,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M
INSTALL := -global driver=cfi.pflash01,property=secure,value=on $(OVMF).secboot.fd \
	-drive id=cd_win,if=none,file=$(ISO),media=cdrom,readonly=on -device ide-cd,drive=cd_win,bus=ide.2,bootindex=2 \
	-drive id=cd_unattend,if=none,file=$(VM)/autounattend.iso,media=cdrom,readonly=on -device ide-cd,drive=cd_unattend,bus=ide.3
define qemu
rm -f $(VM)/swtpm.sock $(VM)/qmp.sock $(VM)/qemu.pid $(VM)/swtpm.pid
swtpm socket --tpmstate dir=$(4) --ctrl type=unixio,path=$(VM)/swtpm.sock --tpm2 --daemon \
	--pid file=$(VM)/swtpm.pid --log file=$(5)/swtpm.log,level=1
for i in {1..30}; do [ -S $(VM)/swtpm.sock ] && break; sleep 0.1; done
[ -S $(VM)/swtpm.sock ] || { echo "swtpm did not start" >&2; exit 1; }
qemu-system-x86_64 -name volume-drivers -enable-kvm -machine q35,smm=on,accel=kvm \
	-global ICH9-LPC.disable_s3=0 -global ICH9-LPC.disable_s4=0 \
	-cpu host,hv_relaxed,hv_spinlocks=0x1fff,hv_vapic,hv_time,hv_vpindex,hv_synic,hv_stimer,hv_reset \
	-smp $(VM_CPUS),sockets=1,cores=$(VM_CPUS),threads=1 -m $(VM_MEM) $(1) -drive if=pflash,format=raw,unit=1,file=$(3) \
	-chardev socket,id=chrtpm,path=$(VM)/swtpm.sock -tpmdev emulator,id=tpm0,chardev=chrtpm -device tpm-crb,tpmdev=tpm0 \
	-drive id=disk0,if=none,file=$(2),format=qcow2,cache=writeback,discard=unmap,detect-zeroes=unmap \
	-device ide-hd,drive=disk0,bus=ide.0,bootindex=1,rotation_rate=1 \
	-netdev user,id=net0,hostfwd=tcp:127.0.0.1:3389-:3389,hostfwd=tcp:127.0.0.1:5985-:5985 -device e1000e,netdev=net0 \
	-vga std -usb -device usb-tablet -device qemu-xhci,id=xhci \
	-device pcie-root-port,id=rp1,chassis=1,slot=1 -device pcie-root-port,id=rp2,chassis=2,slot=2 \
	-display vnc=127.0.0.1:0 -qmp unix:$(VM)/qmp.sock,server=on,wait=off -serial file:$(5)/serial.log -rtc base=utc \
	-msg timestamp=on -action shutdown=pause,panic=pause -D $(5)/qemu.log -d guest_errors \
	-daemonize -pidfile $(VM)/qemu.pid $${WL_START_PAUSED:+-S} </dev/null 2>>$(5)/qemu.stderr || {
	kill $$(cat $(VM)/swtpm.pid) 2>/dev/null; exit 1; }
endef

# $(stop_vm) defines the shell function stop_vm: an ACPI power-down, then quit, then kill.
define stop_vm
stop_vm() {
	pid=$$(cat $(VM)/qemu.pid 2>/dev/null || true)
	running() { [ -n "$$pid" ] && kill -0 $$pid 2>/dev/null; }
	if [ -S $(VM)/qmp.sock ]; then
		$(WLVM) --sock $(VM)/qmp.sock powerdown >/dev/null 2>&1 || true
		for i in {1..45}; do running || break; sleep 1; done
	fi
	if running; then
		$(WLVM) --sock $(VM)/qmp.sock quit >/dev/null 2>&1 || kill $$pid 2>/dev/null || true
		for i in {1..20}; do running || break; sleep 0.5; done
	fi
	kill $$(cat $(VM)/swtpm.pid 2>/dev/null) 2>/dev/null || true
	rm -f $(VM)/qemu.pid $(VM)/swtpm.pid $(VM)/qmp.sock $(VM)/swtpm.sock
	echo "VM stopped."
}
endef

# WinBtrfs is built as it is, out of its tree: the driver by Clang (see clang-mingw64.cmake), the
# rest by GCC. The compilers of some distributions lack things it needs, which
# install/btrfs/compat.h adds.
BTRFS_FLAGS := -idirafter /usr/x86_64-w64-mingw32/include/ddk -include $(CURDIR)/install/btrfs/compat.h
BTRFS_CERT := build/btrfs-signing
DIST := dist

.PHONY: build dist install check test test-loop setup start stop reset clean

build:
	make -C luks
	make -C ext4
	[ -f btrfs/src/zstd/lib/zstd.h ] || { echo "WinBtrfs' sources are missing: git submodule update --init --recursive" >&2; exit 1; }
	cmake -G Ninja -DCMAKE_TOOLCHAIN_FILE=$(CURDIR)/btrfs/mingw-amd64.cmake -DCMAKE_BUILD_TYPE=Release -DWITH_TEST=ON \
		-DCMAKE_C_FLAGS="$(BTRFS_FLAGS)" -DCMAKE_CXX_FLAGS="$(BTRFS_FLAGS)" -S btrfs -B build/btrfs >/dev/null
	cmake --build build/btrfs --target shellbtrfs ubtrfs mkbtrfs test
	cmake -G Ninja -DCMAKE_TOOLCHAIN_FILE=$(CURDIR)/install/btrfs/clang-mingw64.cmake -DCMAKE_BUILD_TYPE=Release \
		-DCMAKE_C_FLAGS="$(BTRFS_FLAGS) -fms-extensions -mllvm -trap-unreachable -Xclang -fasync-exceptions" \
		-DCMAKE_CXX_FLAGS="$(BTRFS_FLAGS)" -S btrfs -B build/btrfs-driver >/dev/null
	cmake --build build/btrfs-driver --target btrfs
	cp build/btrfs-driver/btrfs.sys build/btrfs/
	[ -f $(BTRFS_CERT).key ] || openssl req -x509 -newkey rsa:2048 -nodes -keyout $(BTRFS_CERT).key -out $(BTRFS_CERT).crt \
		-days 3650 -subj "/CN=WinBtrfs Test Signing" -addext basicConstraints=critical,CA:FALSE \
		-addext keyUsage=critical,digitalSignature -addext extendedKeyUsage=codeSigning >/dev/null 2>&1
	mkdir -p $(DIST)/{luks,ext4,btrfs/amd64}
	for f in btrfs.sys shellbtrfs.dll ubtrfs.dll mkbtrfs.exe; do
		osslsigncode sign -certs $(BTRFS_CERT).crt -key $(BTRFS_CERT).key -n WinBtrfs -h sha256 -ph \
			-in build/btrfs/$$f -out build/btrfs/signed.tmp >/dev/null
		mv -f build/btrfs/signed.tmp $(DIST)/btrfs/amd64/$$f
	done
	cp btrfs/src/btrfs.inf btrfs/src/btrfs-vol.inf install/btrfs/install.bat install/btrfs/uninstall.bat $(DIST)/btrfs/
	cp luks/dist/* $(DIST)/luks/
	cp ext4/dist/* $(DIST)/ext4/
	cp install/install.bat install/README.txt LICENSE $(DIST)/
	cp luks/LICENSE $(DIST)/luks/
	cp ext4/LICENSE $(DIST)/ext4/
	cp btrfs/LICENCE $(DIST)/btrfs/LICENSE
	cp btrfs/README.md install/btrfs/LICENSE.gpl3 $(DIST)/btrfs/
	cp btrfs/src/zstd/LICENSE $(DIST)/btrfs/LICENSE.zstd
	cp btrfs/src/zlib/LICENSE $(DIST)/btrfs/LICENSE.zlib
	cmake -G Ninja -DCMAKE_SYSTEM_NAME=Windows -DCMAKE_C_COMPILER=x86_64-w64-mingw32-gcc -DCMAKE_BUILD_TYPE=Release \
		-S tests/guest -B build/guest >/dev/null
	cmake --build build/guest
	# the test driver of F20, signed like WinLUKS (the VM has test signing on)
	osslsigncode sign -certs luks/build/test-signing.crt -key luks/build/test-signing.key -h sha256 \
		-in build/guest/verifydisk.sys -out build/guest/verifydisk.signed >/dev/null
	mv build/guest/verifydisk.signed build/guest/verifydisk.sys
	(cd tests && go vet ./... && go build -o ../build/ ./cmd/wltest ./cmd/wlvm ./cmd/wlqueue)

dist: build
	id=$$(git rev-parse --short HEAD)
	[ -z "$$(git status --porcelain)" ] || id=$$id-dirty
	(cd $(DIST) && cmake -E tar cf ../$$id.zip --format=zip *)
	# the licences want the source code next to the drivers; GitHub's own archives lack the submodules
	git ls-files --recurse-submodules > build/source.txt
	cmake -E tar cf $$id-source.zip --format=zip --files-from=build/source.txt
	ls -l $$id.zip $$id-source.zip

install: build
	make start
	$(PS) --wait 120
	$(PS) 'Add-MpPreference -ExclusionPath C:\install,C:\opt -ErrorAction SilentlyContinue'
	$(WLVM) push 'C:\install' $(DIST)/install.bat $(DIST)/LICENSE
	$(WLVM) push 'C:\install\luks' $(DIST)/luks/*
	$(WLVM) push 'C:\install\ext4' $(DIST)/ext4/*
	$(WLVM) push 'C:\install\btrfs' $(DIST)/btrfs/*.*
	$(WLVM) push 'C:\install\btrfs\amd64' $(DIST)/btrfs/amd64/*
	$(PS) 'cmd /c "C:\install\install.bat $(INSTALL_FLAGS) 2>&1 <nul"; if ($$LASTEXITCODE -ne 0) { throw "install.bat failed" }'
	$(PS) 'Restart-Computer -Force' || true
	sleep 15
	$(PS) --wait 300

check:
	mkdir -p $(TEST_WORK) build/gotmp
	BIN_DIR=$(CURDIR)/build/host_tests WORK=$(TEST_WORK)/host_tests bash tests/unit/run_host_tests.sh
	# GOTMPDIR is for the test binaries alone (/tmp may be noexec): the tests' own temporary
	# files, which t.TempDir puts there too if it is set, belong in /tmp
	(cd tests && GOTMPDIR=$(CURDIR)/build/gotmp go test -exec "env -u GOTMPDIR" ./...)
	FUZZ_BIN=$(CURDIR)/build/fuzz FUZZ_OUT=$(TEST_WORK)/fuzz bash tests/fuzz/run_fuzz.sh $(FUZZ_SECONDS) $(TEST_WORK)/host_tests/images

test: build
	[ -f $(VM)/.setup_done ] || make setup
	mkdir -p $(TEST_WORK)
	build/wltest run --work $(TEST_WORK) $(TEST_FLAGS)

test-loop: build
	make start
	WLTEST_WORK=$(TEST_WORK) build/wlqueue start
	echo "Progress: STATE.txt. To stop: build/wlqueue stop"

setup:
	[ -f $(VM)/.setup_done ] && [ -z "$(FORCE)" ] && { echo "VM already set up (use FORCE=1 to reinstall)."; exit 0; }
	[ -x $(WLVM) ] || (cd tests && go build -o ../build/ ./cmd/wlvm)
	$(WLVM) audit >/dev/null
	[ -f "$(ISO)" ] || { echo "$(ISO) not found: put a Windows 11 ISO there or set ISO=" >&2; exit 1; }
	$(stop_vm)
	trap '[ $$? = 0 ] || { echo "Setup failed, stopping the VM." >&2; stop_vm; }' EXIT
	stop_vm >/dev/null
	rm -rf $(VM)/tpm $(VM)/windows.qcow2 $(VM)/OVMF_VARS.fd $(VM)/autounattend.iso $(VM)/serial.log $(VM)/.setup_done
	mkdir -p $(VM)/tpm
	swtpm_setup --tpmstate $(VM)/tpm --tpm2 --overwrite >/dev/null
	cp /usr/share/OVMF/OVMF_VARS_4M.ms.fd $(VM)/OVMF_VARS.fd
	qemu-img create -f qcow2 $(VM)/windows.qcow2 64G >/dev/null
	xorriso -as mkisofs -R -J -V AUTOUNATTEND -o $(VM)/autounattend.iso $(VM)/unattend_src >/dev/null 2>&1
	echo "Installing Windows unattended, with Secure Boot and a TPM (5-8 minutes)..."
	$(call qemu,$(INSTALL),$(VM)/windows.qcow2,$(VM)/OVMF_VARS.fd,$(VM)/tpm,$(VM))
	for i in {1..10}; do sleep 1; $(WLVM) key spc >/dev/null 2>&1 || true; done # boot from the DVD
	for i in {1..90}; do grep -aqs -- ---WIN11_KVM_READY_END--- $(VM)/serial.log && break; sleep 10; done
	grep -aqs -- ---WIN11_KVM_READY_END--- $(VM)/serial.log || { echo "Timed out waiting for Windows setup." >&2; exit 1; }
	strings $(VM)/serial.log | sed -n '/---WIN11_KVM_READY_BEGIN---/,/---WIN11_KVM_READY_END---/p'
	echo "Restarting without Secure Boot, with test signing on..."
	stop_vm >/dev/null
	$(call qemu,$(OVMF).fd,$(VM)/windows.qcow2,$(VM)/OVMF_VARS.fd,$(VM)/tpm,$(VM))
	$(PS) --wait 90
	$(PS) 'bcdedit.exe /set testsigning on | Out-Null; if ($$LASTEXITCODE -ne 0) { throw "bcdedit failed" }; hostname; bcdedit.exe /enum "{current}" | Select-String testsigning'
	$(PS) 'Restart-Computer -Force' || true
	sleep 15
	$(PS) --wait 120
	touch $(VM)/.setup_done
	echo "VM ready."

start:
	[ -f $(VM)/.setup_done ] || make setup
	if [ -f $(VM)/qemu.pid ] && kill -0 $$(cat $(VM)/qemu.pid) 2>/dev/null; then echo "The VM is running."; exit 0; fi
	mkdir -p $(TEST_WORK)/vm/tpm
	if [ ! -f $(TEST_WORK)/vm/windows.qcow2 ]; then
		cp -a $(VM)/tpm/. $(TEST_WORK)/vm/tpm/
		cp -f $(VM)/OVMF_VARS.fd $(TEST_WORK)/vm/OVMF_VARS.fd
		qemu-img create -f qcow2 -b $(VM)/windows.qcow2 -F qcow2 $(TEST_WORK)/vm/windows.qcow2 >/dev/null
	fi
	$(call qemu,$(OVMF).fd,$(TEST_WORK)/vm/windows.qcow2,$(TEST_WORK)/vm/OVMF_VARS.fd,$(TEST_WORK)/vm/tpm,$(TEST_WORK)/vm)
	echo "VM started (tmpfs overlay in $(TEST_WORK)/vm): VNC 127.0.0.1:5900, RDP 127.0.0.1:3389, WinRM 127.0.0.1:5985"

stop:
	[ -x $(WLVM) ] || (cd tests && go build -o ../build/ ./cmd/wlvm)
	$(stop_vm)
	stop_vm

# throws away the guest's tmpfs overlay (everything written to C: since the base image)
reset:
	[ -x $(WLVM) ] || (cd tests && go build -o ../build/ ./cmd/wlvm)
	$(stop_vm)
	stop_vm
	rm -rf $(TEST_WORK)/vm

clean:
	rm -rf build $(TEST_WORK)
	make -C luks clean
	make -C ext4 clean
