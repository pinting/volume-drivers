// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package nbdcache

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// qemuIO runs qemu-io commands on the server, using QEMU's NBD client. cache is writethrough (all
// writes use FUA), writeback (flushes when closing), or unsafe (never flushes).
func qemuIO(t *testing.T, sock, cache string, cmds ...string) string {
	args := []string{"-f", "raw", "-t", cache}

	for _, c := range cmds {
		args = append(args, "-c", c)
	}

	args = append(args, "nbd+unix:///?socket="+sock)
	out, err := exec.Command("qemu-io", args...).CombinedOutput()

	if err != nil {
		t.Fatalf("qemu-io %v: %v\n%s", cmds, err, out)
	}

	return string(out)
}

// connected runs qemu-io commands in a session that stays connected, and waits until the server has
// received each write. It uses cache=unsafe, but QEMU still flushes when it disconnects. It returns
// a function that ends the session.
func connected(t *testing.T, s *Server, sock string, writes ...string) func() {
	cmd := exec.Command("qemu-io", "-f", "raw", "-t", "unsafe", "nbd+unix:///?socket="+sock)
	in, err := cmd.StdinPipe()

	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	for _, w := range writes {
		want := s.Stats().Writes + 1

		if _, err := io.WriteString(in, w+"\n"); err != nil {
			t.Fatal(err)
		}

		for deadline := time.Now().Add(10 * time.Second); s.Stats().Writes < want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("a write didn't arrive: %+v", s.Stats())
			}
		}
	}

	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

func setup(t *testing.T) (string, *Server) {
	if _, err := exec.LookPath("qemu-io"); err != nil {
		t.Skip("no qemu-io")
	}

	dir := t.TempDir()
	img := filepath.Join(dir, "disk.img")

	if err := os.WriteFile(img, make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Start(img, filepath.Join(dir, "nbd.sock"), 4096)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(s.Stop)

	return img, s
}

func region(t *testing.T, img string, off, n int) []byte {
	b, err := os.ReadFile(img)

	if err != nil {
		t.Fatal(err)
	}

	return b[off : off+n]
}

// TestCacheSemantics checks that writes can be read back before they're durable, and that a flush
// makes them durable. A power cut loses anything that wasn't flushed (p=0) or writes it (p=1).
// Writes with FUA are durable immediately.
func TestCacheSemantics(t *testing.T) {
	img, s := setup(t)
	sock := filepath.Join(filepath.Dir(img), "nbd.sock")

	qemuIO(t, sock, "writeback", "write -P 0xaa 0 64k", "flush")

	end := connected(t, s, sock, "write -P 0xbb 0 64k")
	st := s.Stats()

	if st.Flushes < 1 || st.FUAWrites != 0 || st.PendingAtoms != 16 {
		t.Fatalf("stats after write/flush/write: %+v", st)
	}

	if !bytes.Equal(region(t, img, 0, 65536), bytes.Repeat([]byte{0xaa}, 65536)) {
		t.Fatal("the image doesn't hold the flushed data (or holds the unflushed)")
	}

	res := s.Crash(1, 0)

	end()

	if res.Dropped != 16 || res.Applied != 0 || res.K != "idle" {
		t.Fatalf("crash: %+v", res)
	}

	if !bytes.Equal(region(t, img, 0, 65536), bytes.Repeat([]byte{0xaa}, 65536)) {
		t.Fatal("a dropped write reached the image")
	}

	s.PowerOn()
	qemuIO(t, sock, "writethrough", "write -P 0xdd 131072 4k")

	end = connected(t, s, sock, "write -P 0xcc 65536 8k")

	if !bytes.Equal(region(t, img, 131072, 4096), bytes.Repeat([]byte{0xdd}, 4096)) {
		t.Fatal("a FUA write isn't durable at once")
	}

	if st := s.Stats(); st.FUAWrites != 1 {
		t.Fatalf("FUA writes: %+v", st)
	}

	res = s.Crash(2, 1)

	end()

	if res.Applied != 2 || res.Dropped != 0 {
		t.Fatalf("crash with p=1: %+v", res)
	}

	if !bytes.Equal(region(t, img, 65536, 8192), bytes.Repeat([]byte{0xcc}, 8192)) {
		t.Fatal("an applied write isn't in the image")
	}
}

// TestImageFailure checks that the guest gets an I/O error if the host can't store a write, and
// that Err returns it.
func TestImageFailure(t *testing.T) {
	img, s := setup(t)

	if err := s.Err(); err != nil {
		t.Fatal(err)
	}

	ro, err := os.Open(img) // opened read-only so that writes fail

	if err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.file.Close()

	s.file = ro

	s.mu.Unlock()

	sock := filepath.Join(filepath.Dir(img), "nbd.sock")
	out, err := exec.Command("qemu-io", "-f", "raw", "-t", "writethrough", "-c", "write -P 0xaa 0 4k",
		"nbd+unix:///?socket="+sock).CombinedOutput()

	if err == nil && !bytes.Contains(out, []byte("failed")) {
		t.Fatalf("a write that can't be stored succeeded:\n%s", out)
	}

	if s.Err() == nil {
		t.Fatal("the failure isn't reported")
	}
}

func TestCutCopy(t *testing.T) {
	img, s := setup(t)

	qemuIO(t, s.Socket, "writethrough", "write -P 1 0 64k")

	end := connected(t, s, s.Socket, "write -P 2 0 32k", "write -P 3 0 16k")

	defer end()

	cut := func(p float64) []byte {
		dst := img + ".cut"

		if _, err := s.CopyAfterCut(dst, 7, p); err != nil {
			t.Fatal(err)
		}

		b, err := os.ReadFile(dst)

		if err != nil {
			t.Fatal(err)
		}

		return b
	}

	block := func(b byte) []byte { return bytes.Repeat([]byte{b}, 4096) }

	if none := cut(0); !bytes.Equal(none[:64<<10], bytes.Repeat([]byte{1}, 64<<10)) {
		t.Error("nothing of the cache should be in the copy")
	}

	all := cut(1)

	for i := 0; i < 16; i++ {
		got := all[i*4096 : (i+1)*4096]

		if i < 4 && !bytes.Equal(got, block(2)) && !bytes.Equal(got, block(3)) ||
			i >= 4 && i < 8 && !bytes.Equal(got, block(2)) || i >= 8 && !bytes.Equal(got, block(1)) {
			t.Errorf("block %d isn't one that was written", i)
		}
	}

	// the disk itself hasn't lost anything
	if st := s.Stats(); st.PendingAtoms != 8 || st.Crashes != 0 {
		t.Errorf("the disk changed: %+v", st)
	}
}

// TestRefuseWrites checks that writes fail without changing anything, that the old data can still
// be read, and that later writes work.
func TestRefuseWrites(t *testing.T) {
	_, s := setup(t)

	qemuIO(t, s.Socket, "writethrough", "write -P 1 0 64k")
	s.RefuseWrites(true)

	out, err := exec.Command("qemu-io", "-f", "raw", "-t", "writethrough", "-c", "write -P 2 0 4k", "nbd+unix:///?socket="+s.Socket).CombinedOutput()

	if err == nil && !bytes.Contains(out, []byte("failed")) {
		t.Fatalf("a refused write succeeded:\n%s", out)
	}

	if out := qemuIO(t, s.Socket, "writethrough", "read -P 1 0 64k"); strings.Contains(out, "failed") {
		t.Fatalf("the refused write changed the disk:\n%s", out)
	}

	s.RefuseWrites(false)
	qemuIO(t, s.Socket, "writethrough", "write -P 3 0 64k")

	if out := qemuIO(t, s.Socket, "writethrough", "read -P 3 0 64k"); strings.Contains(out, "failed") {
		t.Fatalf("a write after the refused one was lost:\n%s", out)
	}

	if st := s.Stats(); st.Refused == 0 || s.Err() != nil {
		t.Fatalf("%+v, %v", st, s.Err())
	}
}

func TestFailReads(t *testing.T) {
	_, s := setup(t)
	sock := s.Socket

	qemuIO(t, sock, "writeback", "write -P 1 0 64k")
	s.FailReads(Range{16384, 32768})

	read := func(at string) bool {
		out, _ := exec.Command("qemu-io", "-f", "raw", "-c", "read -P 1 "+at, "nbd+unix:///?socket="+sock).CombinedOutput()

		return strings.Contains(string(out), "read 4096/4096")
	}

	if !read("12k 4k") || read("16k 4k") || read("28k 4k") || !read("32k 4k") {
		t.Error("other sectors fail than those asked for")
	}

	qemuIO(t, sock, "writeback", "write -P 1 16k 4k")

	if !read("16k 4k") || read("20k 4k") {
		t.Error("a sector that was written still fails, or another one doesn't any more")
	}

	if s.Stats().FailedReads == 0 {
		t.Error("failed reads aren't counted")
	}

	s.FailReadsForGood(Range{16384, 32768})
	qemuIO(t, sock, "writeback", "write -P 1 16k 4k")

	if !read("12k 4k") || read("16k 4k") {
		t.Error("a sector that never works again was read, or another one wasn't")
	}

	s.FailReads()

	if !read("20k 4k") {
		t.Error("reads still fail")
	}
}

func TestFailWrites(t *testing.T) {
	_, s := setup(t)
	sock := s.Socket

	qemuIO(t, sock, "writeback", "write -P 1 0 64k")
	s.FailWrites(Range{16384, 32768})

	write := func(at string) bool {
		out, _ := exec.Command("qemu-io", "-f", "raw", "-c", "write -P 2 "+at, "nbd+unix:///?socket="+sock).CombinedOutput()

		return strings.Contains(string(out), "wrote")
	}

	if !write("12k 4k") || write("12k 8k") || write("16k 4k") || write("28k 4k") || !write("32k 4k") {
		t.Error("writes to other parts fail than those asked for")
	}

	qemuIO(t, sock, "writeback", "read -P 1 16k 16k")

	if s.Stats().FailedWrites != 3 {
		t.Errorf("%d failed writes counted, not 3", s.Stats().FailedWrites)
	}

	s.FailWrites()

	if !write("16k 4k") {
		t.Error("writes still fail")
	}
}
