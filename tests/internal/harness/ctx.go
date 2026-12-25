// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Passphrase is the default passphrase for test containers.
const Passphrase = enc.DefaultPassphrase

// Ctx is a single test instance's execution context. Helpers fail fast (like testing.T.Fatal)
// so tests read linearly as steps and assertions.
type Ctx struct {
	*Env
	Test *Test
	Enc  enc.Layer     // active encryption/block layer ("none", "luks", ...)
	FS   fs.FileSystem // active file system (nil for RawBlock tests)
	G    *vm.Guest     // administrator guest session
	Seed uint64        // per-test deterministic seed
	Work string        // this instance's scratch directory (<run work>/t/<instance>), removed when it passes

	// ExpectDriverCorruption tells file system driver cleanup that corrupt-image errors
	// in the kernel log are expected for this test (e.g. E11).
	ExpectDriverCorruption bool

	protected  []protectedRegion
	caches     []*nbdcache.Server
	letters    []string
	cleanupFns []func()
}

type protectedRegion struct {
	desc, image string
	off, length int64
	hash        string
}

// ---- assertions & logging ----

// Fatalf fails the current test immediately with a formatted message.
func (c *Ctx) Fatalf(format string, args ...any) {
	panic(failure{msg: fmt.Sprintf(format, args...)})
}

// Expect fails the test unless cond is true.
func (c *Ctx) Expect(cond bool, format string, args ...any) {
	if !cond {
		c.Fatalf(format, args...)
	}
}

// Must aborts the test with ERROR if err is non-nil (harness/setup error).
func (c *Ctx) Must(err error, what string, args ...any) {
	if err != nil {
		panic(failure{msg: fmt.Sprintf(what, args...) + ": " + err.Error(), isErr: true})
	}
}

// Logf writes a timestamped message to the run log.
func (c *Ctx) Logf(format string, args ...any) {
	report.Logf(format, args...)
}

// EnvInt returns an environment variable's number, or def (for the length of long tests).
func EnvInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}

	return def
}

// ---- paths, caching, cleanup ----

// Path returns a path inside the run's scratch directory.
func (c *Ctx) Path(name string) string {
	return filepath.Join(c.Work, name)
}

// SharedPath returns a path in the run's shared scratch directory, for artifacts cached
// across test instances (Cache); it outlives the per-test directories.
func (e *Env) SharedPath(name string) string {
	return filepath.Join(e.Work, "shared", name)
}

// SharedRAMPath is SharedPath on a tmpfs, for the little that needs one (files with large xattrs).
func (e *Env) SharedRAMPath(name string) string {
	return filepath.Join(filepath.Dir(e.VM.Dir), "shared", name)
}

// Tool returns the guest path to a deployed test tool binary.
func (c *Ctx) Tool(name string) string {
	return c.G.ToolDir + `\` + name
}

// Letter allocates the next unused test drive letter (P, Q, R, ...).
func (c *Ctx) Letter() string {
	l := string(rune('P' + len(c.letters)))
	c.letters = append(c.letters, l)

	return l
}

// Defer registers a cleanup callback run in LIFO order when the test ends.
func (c *Ctx) Defer(fn func()) {
	c.cleanupFns = append(c.cleanupFns, fn)
}

// Cache computes a value once per run and reuses it across test instances.
func (c *Ctx) Cache(key string, compute func() any) any {
	if v, ok := c.cache[key]; ok {
		return v
	}

	v := compute()
	c.cache[key] = v

	return v
}

// ---- protected host image regions ----

// Protect records the SHA-256 of a byte range that must remain unchanged until the test ends.
func (c *Ctx) Protect(desc, img string, off, length int64) {
	h, err := image.RegionSHA256(img, off, length)

	c.Must(err, "hashing %s", img)

	c.protected = append(c.protected, protectedRegion{desc, img, off, length, h})
}

func (c *Ctx) checkProtected(img string) {
	var keep []protectedRegion

	for _, p := range c.protected {
		if p.image != img {
			keep = append(keep, p)

			continue
		}

		h, err := image.RegionSHA256(p.image, p.off, p.length)

		c.Must(err, "hashing %s", img)
		c.Expect(h == p.hash, "protected region changed: %s", p.desc)
	}

	c.protected = keep
}

// DoneWith verifies all protected regions of img and removes the file.
func (c *Ctx) DoneWith(img string) {
	c.checkProtected(img)

	_ = os.Remove(img)
}

// ---- guest disk management ----

// DiskOpts re-exports VM disk attachment options.
type DiskOpts = vm.DiskOpts

// Attach hot-plugs img into the VM as test disk id and returns its Windows disk number.
func (c *Ctx) Attach(id, img string, o DiskOpts) int {
	o.Serial = vm.SerialOf(id)

	c.Must(c.VM.Attach(id, img, o), "attaching %s", id)

	diskNum, err := c.G.WaitDisk(o.Serial, time.Minute)

	c.Must(err, "attaching %s", id)
	// Windows remembers the Offline state for reused PCIe hotplug NVMe ports and USB serials.
	c.PS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", diskNum), time.Minute)

	if o.Cache != nil {
		c.Must(c.G.EnableWriteCache(o.Serial), "enabling write cache on %s", id)

		diskNum, err = c.G.WaitDisk(o.Serial, time.Minute)

		c.Must(err, "waiting for %s after enabling write cache", id)
	}

	return diskNum
}

// Detach unplugs test disk id from the VM.
func (c *Ctx) Detach(id string) {
	c.Must(c.VM.Detach(id), "detaching %s", id)
}

// DetachAll unplugs all test disks from the VM.
func (c *Ctx) DetachAll() {
	c.Must(c.VM.DetachAll(), "detaching test disks")
}

// DiskNumber waits for test disk id (e.g. after a reboot) and returns its Windows disk number.
func (c *Ctx) DiskNumber(id string) int {
	n, err := c.G.WaitDisk(vm.SerialOf(id), time.Minute)

	c.Must(err, "finding disk %s", id)

	return n
}

// CacheDisk starts an in-process NBD volatile write cache in front of img.
func (c *Ctx) CacheDisk(id, img string, atom int) *nbdcache.Server {
	s, err := nbdcache.Start(img, c.Path("nbd_"+id+".sock"), atom)

	c.Must(err, "starting cache disk %s", id)

	c.caches = append(c.caches, s)

	return s
}

// ---- guest command & file helpers ----

// RenderPS substitutes {{key}} placeholders in a multi-line PowerShell script template.
func RenderPS(tmpl string, vars map[string]string) string {
	pairs := make([]string, 0, len(vars)*2)

	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}

	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// PS runs a PowerShell script; transport errors abort the test, script exit codes do not.
func (c *Ctx) PS(script string, timeout time.Duration) vm.PSResult {
	r, err := c.G.PS(script, timeout)

	c.Must(err, "PowerShell (%s)", report.Head(strings.TrimSpace(script), 200))

	return r
}

// MustPS runs a PowerShell script that must exit 0 and returns its stdout.
func (c *Ctx) MustPS(script string, timeout time.Duration) string {
	out, err := c.G.MustPS(script, timeout)

	c.Must(err, "PowerShell")

	return out
}

// Run runs a command line in the guest (PowerShell syntax); returns the last program's exit code, and
// what was printed.
func (c *Ctx) Run(command string, timeout time.Duration) (rc int, out string) {
	rc, out, err := c.G.Run(command, timeout)

	c.Must(err, "running %s", report.Head(command, 200))

	return rc, out
}

// GuestMemMiB returns the guest's physical memory and the part of it that is free, in MiB
// (memory-pressure tests size their hogs from it, so they work with any).
func (c *Ctx) GuestMemMiB() (total, free int) {
	out := c.MustPS(`$os = Get-CimInstance Win32_OperatingSystem; "$([int]($os.TotalVisibleMemorySize/1024)) $([int]($os.FreePhysicalMemory/1024))"`, time.Minute)
	_, err := fmt.Sscan(out, &total, &free)

	c.Must(err, "the guest's memory: %q", out)

	return total, free
}

// SHA computes the SHA-256 hex digest of a file inside the guest.
func (c *Ctx) SHA(path string) string {
	h, err := c.G.SHA256(path)

	c.Must(err, "hashing %s", path)

	return h
}

// Text reads a text file from the guest (empty string if missing).
func (c *Ctx) Text(path string) string {
	return c.G.Text(path)
}

// WaitText waits until a guest text file contains want, and returns what is in it.
func (c *Ctx) WaitText(path, want string, timeout time.Duration) string {
	var text string
	ok := wait.Until(timeout, 100*time.Millisecond, func() bool {
		text = c.Text(path)

		return strings.Contains(text, want)
	})

	c.Expect(ok, "%s: no %q within %s:\n%s", path, want, timeout, report.Tail(text, 2000))

	return text
}

// Remove deletes a file in the guest, if it's there.
func (c *Ctx) Remove(path string) {
	c.PS("Remove-Item -Force -LiteralPath "+vm.Quote(path)+" -ErrorAction SilentlyContinue", time.Minute)
}

// Spawn launches a background command in the guest that goes on by itself.
func (c *Ctx) Spawn(cmd, outFile string) int {
	pid, err := c.G.Spawn(fmt.Sprintf("cmd /c %s > %s 2>&1", cmd, outFile))

	c.Must(err, "spawning %s", cmd)

	return pid
}

// Hold starts a program that keeps something open (see vm.Guest.Hold), and returns its pid once it does.
func (c *Ctx) Hold(script string) int {
	pid, err := c.G.Hold(script)

	c.Must(err, "keeping something open")

	return pid
}

// HoldFile starts a program that has a file open for reading.
func (c *Ctx) HoldFile(path string) int {
	return c.Hold(`$f = [IO.File]::OpenRead(` + vm.Quote(path) + `)`)
}

// HoldOpen starts a program that has a file open for reading and writing, and shares it; it's made if it isn't there.
func (c *Ctx) HoldOpen(path string) int {
	return c.Hold(vm.OpenShared(path))
}

// WaitPIDs blocks until all given guest PIDs have exited.
func (c *Ctx) WaitPIDs(pids []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)

	for _, pid := range pids {
		c.Must(c.G.WaitExit(pid, max(time.Until(deadline), 0)), "waiting for the programs")
	}
}

// Push copies host files into the guest's tool directory.
func (c *Ctx) Push(paths ...string) {
	c.Must(c.G.Push(c.G.ToolDir, paths...), "pushing files")
}

// TreeGuest is the guest staging directory for PushTree.
const TreeGuest = `C:\wltree`

// PushTree generates the deterministic test tree on the host, pushes it to TreeGuest,
// and returns its expected SHA-256 manifest.
func (c *Ctx) PushTree() image.Tree {
	t, err := image.MakeTree(c.Path("tree"), c.Seed)

	c.Must(err, "making test tree")
	c.Must(c.G.PushTree(c.Path("tree"), TreeGuest), "pushing test tree")

	return t
}

// CopyTree copies TreeGuest into letter:\sub using robocopy.
func (c *Ctx) CopyTree(letter, sub string) {
	rc, out := c.Run(fmt.Sprintf(`robocopy %s %s:\%s /E /R:0 /W:0 /NFL /NDL /NJH /NP`, TreeGuest, letter, sub), 30*time.Minute)

	c.Expect(rc >= 0 && rc < 8, "robocopy to %s: failed (%d):\n%s", letter, rc, report.Tail(out, 2000))
}

// GuestTree hashes all files under root in the guest.
func (c *Ctx) GuestTree(root string) image.Tree {
	t, err := c.G.TreeHashes(root)

	c.Must(err, "hashing %s", root)

	return t
}

// Eject asks for the safe removal of a test disk, as the tray icon does; returns ejector.exe's
// output: EJECT_OK, or EJECT_VETOED and by whom.
func (c *Ctx) Eject(id string) string {
	return c.PS(c.Tool("ejector.exe")+" "+vm.SerialOf(id), 0).Stdout
}

// EjectIdle safely removes a disk that nothing uses. Explorer, Defender or the indexer may look at
// a new volume just then and veto it: a user tries again, as this does.
func (c *Ctx) EjectIdle(id string) {
	var out string
	ok := wait.Until(20*time.Second, time.Second, func() bool {
		if out = c.Eject(id); !strings.Contains(out, "EJECT_OK") {
			c.Logf("safe removal of %s refused when idle:\n%s", id, out)

			return false
		}

		return true
	})

	c.Expect(ok, "safe removal of the idle disk %s failed:\n%s", id, out)
}

// WaitFaults waits until Driver Verifier makes allocations fail: it starts a minute after the boot.
func (c *Ctx) WaitFaults() {
	c.Expect(wait.Until(3*time.Minute, 5*time.Second, func() bool { return c.faults() > 0 }), "no allocation failed within 3 minutes")
}

var failedAllocsRE = regexp.MustCompile(`(?i)allocations failed deliberately\s*:\s*(\d+)`)

func (c *Ctx) faults() (n int) {
	if m := failedAllocsRE.FindStringSubmatch(c.PS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout); m != nil {
		n, _ = strconv.Atoi(m[1])
	}

	return n
}

// ExpectFaults checks that the low-resources simulation did fail allocations; returns how many.
func (c *Ctx) ExpectFaults() int {
	n := c.faults()

	c.Expect(n > 0, "low-resources simulation failed 0 allocations")

	return n
}

// ---- file system checks ----

// Chkdsk runs read-only chkdsk on letter: (skipped for HostOnly file systems).
func (c *Ctx) Chkdsk(letter string) (bool, string) {
	if c.FS != nil && c.FS.Caps().HostOnly {
		return true, "chkdsk does not support " + c.FS.Windows()
	}

	out := c.PS(fmt.Sprintf(`chkdsk %s: 2>&1 | Out-String -Width 200; "CHKDSK_RC=$LASTEXITCODE"`, letter), 30*time.Minute).Stdout
	m := regexp.MustCompile(`CHKDSK_RC=(\d+)`).FindStringSubmatch(out)
	ok := m != nil && m[1] == "0" && strings.Contains(out, "found no problems")

	var lines []string

	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", "\n"), "\n") {
		trimmed := strings.TrimSpace(l)

		if trimmed != "" && !strings.HasPrefix(trimmed, "Progress:") && !strings.HasPrefix(trimmed, "Phase duration") {
			lines = append(lines, strings.TrimRight(l, " "))
		}
	}

	out = strings.Join(lines, "\n")

	if !ok && c.FS != nil {
		if tol, why := c.FS.ChkdskTolerates(out); tol {
			c.Logf("chkdsk %s: %s", letter, why)

			ok = true
		} else if why != "" {
			out += "\n(" + why + ")"
		}
	}

	return ok, out
}

// ExpectChkdsk asserts that read-only chkdsk finds no problems on letter:.
func (c *Ctx) ExpectChkdsk(letter string) {
	ok, out := c.Chkdsk(letter)

	c.Expect(ok, "chkdsk %s: reported problems:\n%s", letter, report.Tail(out, 3000))
}

// Format formats letter: with the active file system.
func (c *Ctx) Format(letter, label string) {
	c.Must(enc.FormatVolume(c.G, letter, c.FS, label), "formatting %s:", letter)
}

// HostCheckFS verifies a plaintext file system image on the host with FS.Check.
func (c *Ctx) HostCheckFS(img, what string) {
	ok, out, err := c.FS.Check(img)

	c.Must(err, "checking %s", what)
	c.Expect(ok, "%s: host %s check reported problems:\n%s", what, c.FS.Windows(), report.Tail(out, 2000))
}

// HostReadFS reads all files from a plaintext file system image on the host.
func (c *Ctx) HostReadFS(img string) image.Tree {
	t, err := c.FS.Read(img, c.Work)

	c.Must(err, "reading %s on host", img)

	return t
}
