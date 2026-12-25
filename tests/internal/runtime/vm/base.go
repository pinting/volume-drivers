// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
)

// debuggerURL is Microsoft's WinDbg package, for the command line debugger in it (and Sysinternals' Handle, which goes with it).
const debuggerURL = "https://windbg.download.prss.microsoft.com/dbazure/prod/1-2612-1001-0/windbg.msixbundle"

// BuildBase makes the base image from a Windows 11 DVD image: Windows PE applies it to a disk (vm/image/apply.cmd),
// Windows starts for the first time and is trimmed (trim.ps1). agentExe is the built wlagent.exe. The disk with
// nothing but Microsoft's files is kept as <base>.applied until all is done, and used if it's there: an
// interrupted build, or changed scripts, don't write those gigabytes to the SSD again.
func (m *Machine) BuildBase(iso, agentExe string) error {
	src := filepath.Join(filepath.Dir(m.Base), "image")
	scratch := filepath.Join(filepath.Dir(m.Dir), "image")

	if err := errors.Join(m.discard(), os.RemoveAll(scratch), os.RemoveAll(m.layerDir()), os.MkdirAll(scratch, 0o755)); err != nil {
		return err
	}

	defer os.RemoveAll(scratch)

	stick := filepath.Join(scratch, "pe.img")

	if err := makePE(iso, src, scratch, agentExe); err != nil {
		return err
	}

	applied := m.Base + ".applied"

	if _, err := os.Stat(applied); err != nil {
		report.Logf("image: Windows PE applies Windows to the disk")

		_, err := hostexec.Must(nil, "qemu-img", "create", "-q", "-f", "qcow2", applied, "48G")

		if err == nil {
			err = m.runPE(stick, iso, applied)
		}

		if err != nil {
			_ = os.Remove(applied)

			return fmt.Errorf("applying Windows to the disk: %w", err)
		}
	}

	report.Logf("image: Windows PE changes Windows")

	if err := m.newTop(applied); err != nil {
		return err
	}

	if err := m.runPE(stick, "", m.top()); err != nil {
		return err
	}

	_ = os.Remove(stick)
	dbg := filepath.Join(filepath.Dir(filepath.Dir(agentExe)), "debugger")

	if err := fetchDebugger(dbg, scratch); err != nil {
		return err
	}

	report.Logf("image: the first start of Windows")

	if err := m.firstBoot(); err != nil {
		return err
	}

	g := m.Guest

	if err := errors.Join(g.Push(`C:\wl`, filepath.Join(src, "services-off.txt")), g.PushTree(dbg, `C:\wl\dbg`)); err != nil {
		return err
	}

	for _, script := range []string{"trim.ps1", "cleanup.ps1"} {
		report.Logf("image: %s", script)

		text, err := os.ReadFile(filepath.Join(src, script))

		if err != nil {
			return err
		}

		out, err := g.MustRunPS(string(text), 2*time.Hour)

		report.Logf("%s", strings.ReplaceAll(strings.TrimSpace(out), "\r", ""))

		if err != nil {
			return err
		}

		// what was removed goes at the next start; the services' settings show only then, too
		if err := m.goDown("/r"); err != nil {
			return err
		}

		if err := m.q.quit(); err != nil {
			return err
		}

		if err := m.firstBoot(); err != nil {
			return err
		}
	}

	out, err := g.MustRunPS(`$os = Get-CimInstance Win32_OperatingSystem
"$($os.Caption) $([Environment]::OSVersion.Version): $([int](($os.TotalVisibleMemorySize - $os.FreePhysicalMemory) / 1024)) MiB of memory in use, " +
"$(@(Get-Service | Where-Object Status -eq Running).Count) services, $(@(Get-Process).Count) processes, " +
"$([int]((Get-Volume C).Size / 1MB - (Get-Volume C).SizeRemaining / 1MB)) MiB on C:"
Get-ChildItem C:\ -Force -File | ForEach-Object { "$($_.Name) $([int]($_.Length / 1MB)) MiB" }`, 10*time.Minute)

	if err != nil {
		return err
	}

	report.Logf("image: %s", strings.ReplaceAll(strings.TrimSpace(out), "\r", ""))

	if err := m.ShutDown(); err != nil {
		return err
	}

	report.Logf("image: writing %s", m.Base)

	if _, err := hostexec.Must(nil, "qemu-img", "convert", "-O", "qcow2", m.top(), m.Base+".new"); err != nil {
		return err
	}

	if err := errors.Join(os.Chmod(m.Base+".new", 0o444), os.Rename(m.Base+".new", m.Base), os.Remove(applied), m.discard()); err != nil {
		return err
	}

	report.Logf("image: done, %d MiB", allocated(m.Base)>>20)

	return nil
}

// makePE makes a USB stick with the DVD's Windows PE that runs apply.cmd: pe.img in scratch.
func makePE(iso, src, scratch, agentExe string) error {
	report.Logf("image: making a Windows PE of the DVD's")

	script := `set -euo pipefail
iso=$1 src=$2 scratch=$3 agent=$4
7z x -y -o"$scratch/pe" "$iso" boot efi bootmgr.efi sources/boot.wim >/dev/null
wimlib-imagex export "$scratch/pe/sources/boot.wim" 1 "$scratch/boot.wim" --boot >/dev/null
rm "$scratch/pe/sources/boot.wim"
mkdir "$scratch/add"
cp "$src"/* "$agent" "$scratch/add/"
# (cmd.exe and diskpart want CR LF)
sed -i 's/\r*$/\r/' "$scratch"/add/*.{cmd,txt,reg}
printf 'delete /Windows/System32/startnet.cmd\nadd "%s" /Windows/System32/startnet.cmd\nadd "%s" /image\n' "$scratch/add/apply.cmd" "$scratch/add" |
	wimlib-imagex update "$scratch/boot.wim" 1 >/dev/null
mv "$scratch/boot.wim" "$scratch/pe/sources/"
truncate -s 1G "$scratch/pe.img"
mformat -i "$scratch/pe.img" -F -v WLPE ::
touch "$scratch/pe/wlvm.txt"
mcopy -s -i "$scratch/pe.img" "$scratch"/pe/* ::
rm -r "$scratch/pe" "$scratch/add"`

	_, err := hostexec.Must(nil, "bash", "-c", script, "pe", iso, src, scratch, agentExe)

	return err
}

// runPE boots Windows PE from stick, whose apply.cmd works on disk.
func (m *Machine) runPE(stick, dvd, disk string) (err error) {
	if m.q, err = startQEMU(m.Dir, hardware{disk: disk, boot: stick, cdrom: dvd, memory: m.Memory, cpus: m.CPUs}); err != nil {
		return err
	}

	st := m.q.waitStatus(30*time.Minute, "shutdown")
	problem := ""

	if st != "shutdown" {
		problem = m.Diagnose("pe")
	}

	if err := m.q.quit(); err != nil {
		return err
	}

	r, err := hostexec.Run(nil, time.Minute, "mtype", "-i", stick, "::/apply.log")

	if err != nil || problem != "" || !strings.Contains(r.Output(), "apply.cmd ended with 0") {
		return fmt.Errorf("Windows PE failed (%s):\n%s", problem, report.Tail(r.Output(), 3000))
	}

	return nil
}

// firstBoot starts a Windows that Setup or servicing still works on: it may restart itself a few times until its
// user is logged on.
func (m *Machine) firstBoot() error {
	for range 6 {
		var err error

		if m.q, err = startQEMU(m.Dir, hardware{disk: m.top(), memory: m.Memory, cpus: m.CPUs}); err != nil {
			return err
		}

		if err = m.waitReady(20 * time.Minute); err == nil {
			return nil
		}

		if _, ended, _ := m.q.state(); ended != "guest-reset" {
			return fmt.Errorf("the first start of Windows: %w: %s", err, m.Diagnose("first"))
		}

		if err := m.q.quit(); err != nil {
			return err
		}
	}

	return errors.New("the first start of Windows doesn't come to an end")
}

// fetchDebugger downloads the debugger to dir, if it isn't there. scratch: for the 1.2 GB package.
func fetchDebugger(dir, scratch string) error {
	if _, err := os.Stat(filepath.Join(dir, "cdb.exe")); err == nil {
		return nil
	}

	report.Logf("image: fetching the debugger")

	script := `set -euo pipefail
cd "$1"
curl -fsSL -o bundle "$2"
7z e -y bundle windbg_win-x64.msix >/dev/null
rm bundle
7z x -y -omsix ./*.msix 'amd64/*' >/dev/null
rm ./*.msix
cd msix/amd64
rm -r ttd winext/sos DebuggerDocs.zip
curl -fsSL -o handle64.exe https://live.sysinternals.com/handle64.exe
mkdir -p "$3"
cp -r . "$3.new"
rm -r "$3" "$1/msix"
mv "$3.new" "$3"`

	_, err := hostexec.Must(nil, "bash", "-c", script, "dbg", scratch, debuggerURL, dir)

	return err
}
