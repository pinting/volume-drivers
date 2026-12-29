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

// debuggerURL is Microsoft's WinDbg package, from which we use the command line debugger. We also
// use Handle from Sysinternals.
const debuggerURL = "https://windbg.download.prss.microsoft.com/dbazure/prod/1-2612-1001-0/windbg.msixbundle"

const measureScript = `$os = Get-CimInstance Win32_OperatingSystem
"$($os.Caption) $([Environment]::OSVersion.Version): $([int](($os.TotalVisibleMemorySize - $os.FreePhysicalMemory) / 1024)) MiB of memory in use, " +
"$(@(Get-Service | Where-Object Status -eq Running).Count) services, $(@(Get-Process).Count) processes, " +
"$([int]((Get-Volume C).Size / 1MB - (Get-Volume C).SizeRemaining / 1MB)) MiB on C:"
Get-ChildItem C:\ -Force -File | ForEach-Object { "$($_.Name) $([int]($_.Length / 1MB)) MiB" }`

// baseBuild contains the files used for building the base image.
type baseBuild struct {
	*Machine
	iso      string // the Windows 11 DVD
	agent    string // wlagent.exe
	source   string // vm/image
	scratch  string // directory in RAM
	stick    string // USB stick with Windows PE
	applied  string // the disk after applying Windows, with nothing but Microsoft's files
	debugger string // directory containing the debugger
}

// BuildBase creates the base image from a Windows 11 DVD image. Windows PE applies this to a disk
// (vm/image/apply.cmd), and then Windows is started for the first time and trimmed (trim.ps1). The
// disk with nothing but Microsoft's files is kept as <base>.applied until everything is finished,
// and used again if it exists. This avoids writing several gigabytes to the SSD again if the build
// was interrupted or the scripts have changed.
func (m *Machine) BuildBase(iso, agentExe string) error {
	scratch := filepath.Join(filepath.Dir(m.Dir), "image")
	b := &baseBuild{
		Machine:  m,
		iso:      iso,
		agent:    agentExe,
		source:   filepath.Join(filepath.Dir(m.Base), "image"),
		scratch:  scratch,
		stick:    filepath.Join(scratch, "pe.img"),
		applied:  m.Base + ".applied",
		debugger: filepath.Join(filepath.Dir(filepath.Dir(agentExe)), "debugger"),
	}

	defer os.RemoveAll(scratch)

	for _, step := range []func() error{b.clear, b.createPE, b.applyWindows, b.changeWindows, b.fetchDebugger, b.startWindows, b.trimWindows, b.measure, b.save} {
		if err := step(); err != nil {
			return err
		}
	}

	return nil
}

func (b *baseBuild) clear() error {
	return errors.Join(b.discard(), os.RemoveAll(b.scratch), os.RemoveAll(b.layerDir()), os.MkdirAll(b.scratch, 0o755))
}

// applyWindows makes Windows PE copy Windows from the DVD to an empty disk.
func (b *baseBuild) applyWindows() error {
	if _, err := os.Stat(b.applied); err == nil {
		return nil
	}

	report.Logf("image: Windows PE applies Windows to the disk")

	_, err := hostexec.Must(nil, "qemu-img", "create", "-q", "-f", "qcow2", b.applied, "48G")

	if err == nil {
		err = b.runPE(b.iso, b.applied)
	}

	if err != nil {
		_ = os.Remove(b.applied)

		return fmt.Errorf("failed to apply Windows to the disk: %w", err)
	}

	return nil
}

// changeWindows makes Windows PE modify the Windows installation before it has been started.
func (b *baseBuild) changeWindows() error {
	report.Logf("image: Windows PE changes Windows")

	if err := b.createTop(b.applied); err != nil {
		return err
	}

	if err := b.runPE("", b.top()); err != nil {
		return err
	}

	return os.Remove(b.stick)
}

func (b *baseBuild) startWindows() error {
	report.Logf("image: the first start of Windows")

	if err := b.firstBoot(); err != nil {
		return err
	}

	return errors.Join(
		b.Guest.Push(`C:\wl`, filepath.Join(b.source, "services-off.txt")),
		b.Guest.PushTree(b.debugger, `C:\wl\dbg`),
	)
}

// trimWindows removes what the tests don't need. The files only disappear at the next start, which
// is also when changes to the services take effect.
func (b *baseBuild) trimWindows() error {
	for _, script := range []string{"trim.ps1", "cleanup.ps1"} {
		report.Logf("image: %s", script)

		text, err := os.ReadFile(filepath.Join(b.source, script))

		if err != nil {
			return err
		}

		if err := b.logOutput(string(text), 2*time.Hour); err != nil {
			return err
		}

		if err := b.goDown("/r"); err != nil {
			return err
		}

		if err := b.q.quit(); err != nil {
			return err
		}

		if err := b.firstBoot(); err != nil {
			return err
		}
	}

	return nil
}

func (b *baseBuild) measure() error {
	return b.logOutput(measureScript, 10*time.Minute)
}

func (b *baseBuild) logOutput(script string, timeout time.Duration) error {
	out, err := b.Guest.MustRunPS(script, timeout)

	report.Logf("image: %s", strings.ReplaceAll(strings.TrimSpace(out), "\r", ""))

	return err
}

// save merges the layer written by Windows and everything below it into the base image.
func (b *baseBuild) save() error {
	if err := b.ShutDown(); err != nil {
		return err
	}

	report.Logf("image: writing %s", b.Base)

	written := b.Base + ".new"

	if _, err := hostexec.Must(nil, "qemu-img", "convert", "-O", "qcow2", b.top(), written); err != nil {
		return err
	}

	if err := errors.Join(os.Chmod(written, 0o444), os.Rename(written, b.Base), os.Remove(b.applied), b.discard()); err != nil {
		return err
	}

	report.Logf("image: done, %d MiB", getAllocated(b.Base)>>20)

	return nil
}

// createPE creates pe.img in scratch, a USB stick with Windows PE from the DVD which runs
// apply.cmd.
func (b *baseBuild) createPE() error {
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

	_, err := hostexec.Must(nil, "bash", "-c", script, "pe", b.iso, b.source, b.scratch, b.agent)

	return err
}

// runPE boots Windows PE and runs apply.cmd on disk.
func (b *baseBuild) runPE(dvd, disk string) error {
	q, err := startQEMU(b.Dir, hardware{disk: disk, boot: b.stick, cdrom: dvd, memory: b.Memory, cpus: b.CPUs})

	if err != nil {
		return err
	}

	b.q = q
	problem := ""

	if q.waitStatus(30*time.Minute, "shutdown") != "shutdown" {
		problem = b.Diagnose("pe")
	}

	if err := q.quit(); err != nil {
		return err
	}

	log, err := hostexec.Run(nil, time.Minute, "mtype", "-i", b.stick, "::/apply.log")

	if err != nil || problem != "" || !strings.Contains(log.Output(), "apply.cmd ended with 0") {
		return fmt.Errorf("Windows PE failed (%s):\n%s", problem, report.Tail(log.Output(), 3000))
	}

	return nil
}

// firstBoot starts a Windows that's still being set up or serviced. It can restart itself several
// times before the user is logged on.
func (b *baseBuild) firstBoot() error {
	for range 6 {
		q, err := startQEMU(b.Dir, hardware{disk: b.top(), memory: b.Memory, cpus: b.CPUs})

		if err != nil {
			return err
		}

		b.q = q

		if err = b.waitReady(20 * time.Minute); err == nil {
			return nil
		}

		if q.readState().ended != "guest-reset" {
			return fmt.Errorf("the first start of Windows: %w: %s", err, b.Diagnose("first"))
		}

		if err := q.quit(); err != nil {
			return err
		}
	}

	return errors.New("the first start of Windows doesn't come to an end")
}

// fetchDebugger downloads the debugger if necessary. The package is 1.2 GB.
func (b *baseBuild) fetchDebugger() error {
	if _, err := os.Stat(filepath.Join(b.debugger, "cdb.exe")); err == nil {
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

	_, err := hostexec.Must(nil, "bash", "-c", script, "dbg", b.scratch, debuggerURL, b.debugger)

	return err
}
