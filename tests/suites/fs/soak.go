package fs

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "S1",
		Name:  "soak",
		Run:   soak,
		Bench: true, // long: runs only when --only names it
		Title: "soak: SOAK_MINUTES=20 of daily use from four parallel jobs (robocopy of a 1,500-file tree, a 256 MiB " +
			"file copied in and out, small-file churn, appends with write-through flushes), every copy verified by hash; " +
			"chkdsk/fsck and the host reader at the end",
	})
}

var soakResult = regexp.MustCompile(`SOAK (\w+) rounds=(\d+) errors=(\d+)`)

// soak keeps a volume busy the way a working day does, for minutes rather than the seconds
// of the other tests, with every job checking what it wrote.
func soak(c *harness.Ctx) {
	minutes := 20
	if s := os.Getenv("SOAK_MINUTES"); s != "" {
		minutes, _ = strconv.Atoi(s)
	}
	v := c.NewVolume(harness.VolumeSpec{ID: "s1", Size: 3 * GiB, NVMe: true, Label: "SOAK"})
	vol := v.Letter + ":"

	r := c.PS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$vol = '%[1]s'; $src = 'C:\soak_src'; $big = 'C:\soak_big.bin'
$deadline = (Get-Date).AddMinutes(%[2]d)

# the source tree: 1,500 files of 1 KiB..512 KiB (log-uniform), 30 directories, fixed content
Remove-Item -Recurse -Force $src -EA SilentlyContinue
$rnd = New-Object System.Random 1234
foreach ($i in 0..1499) {
    $d = Join-Path $src ('d{0:D2}' -f ($i %% 30)); if (-not (Test-Path $d)) { New-Item -ItemType Directory $d | Out-Null }
    $b = New-Object byte[] ([int][Math]::Pow(2, 10 + $rnd.NextDouble() * 9)); $rnd.NextBytes($b)
    [IO.File]::WriteAllBytes((Join-Path $d ('f{0:D4}.bin' -f $i)), $b)
}
$b = New-Object byte[] (1MB); $f = [IO.File]::Create($big)
foreach ($i in 1..256) { $rnd.NextBytes($b); $f.Write($b, 0, $b.Length) }; $f.Close()

$tree = {
    param($vol, $src, $deadline)
    $ErrorActionPreference = 'Stop'; $n = 0; $err = 0
    $want = @{}; Get-ChildItem -Recurse -File $src | ForEach-Object { $want[$_.FullName.Substring($src.Length)] = (Get-FileHash $_.FullName).Hash }
    while ((Get-Date) -lt $deadline) {
        $dst = "$vol\tree$n"
        robocopy $src $dst /E /MT:8 /NFL /NDL /NJH /NJS /NP | Out-Null
        if ($LASTEXITCODE -ge 8) { $err++; "tree ${n}: robocopy exit $LASTEXITCODE" }
        foreach ($k in $want.Keys) {
            $p = $dst + $k
            if (-not (Test-Path -LiteralPath $p) -or (Get-FileHash -LiteralPath $p).Hash -ne $want[$k]) { $err++; "tree ${n}: $k differs or is missing" }
        }
        if ($n -ge 2) { Remove-Item -Recurse -Force "$vol\tree$($n - 2)" }
        $n++
    }
    "SOAK tree rounds=$n errors=$err"
}
$bigjob = {
    param($vol, $big, $deadline)
    $ErrorActionPreference = 'Stop'; $n = 0; $err = 0; $h = (Get-FileHash $big).Hash
    while ((Get-Date) -lt $deadline) {
        Copy-Item $big "$vol\big$n.bin"
        Copy-Item "$vol\big$n.bin" "$env:TEMP\soak_back.bin" -Force
        if ((Get-FileHash "$vol\big$n.bin").Hash -ne $h -or (Get-FileHash "$env:TEMP\soak_back.bin").Hash -ne $h) { $err++; "big $n differs" }
        if ($n -ge 1) { Remove-Item "$vol\big$($n - 1).bin" }
        $n++
    }
    Remove-Item "$env:TEMP\soak_back.bin" -EA SilentlyContinue
    "SOAK big rounds=$n errors=$err"
}
$churn = {
    param($vol, $deadline)
    $ErrorActionPreference = 'Stop'; $n = 0; $err = 0; $d = "$vol\churn"
    New-Item -ItemType Directory -Force $d | Out-Null
    while ((Get-Date) -lt $deadline) {
        foreach ($i in 0..499) { [IO.File]::WriteAllText("$d\c$i.txt", "round $n file $i " + ('x' * ($i * 7))) }
        foreach ($i in 0..499) { Rename-Item "$d\c$i.txt" "r$i.txt" }
        foreach ($i in 0..499) {
            if ([IO.File]::ReadAllText("$d\r$i.txt") -ne ("round $n file $i " + ('x' * ($i * 7)))) { $err++; "churn ${n}: r$i.txt differs" }
        }
        Get-ChildItem $d -File | Remove-Item
        $n++
    }
    "SOAK churn rounds=$n errors=$err"
}
$append = {
    param($vol, $deadline)
    $ErrorActionPreference = 'Stop'; $n = 0; $err = 0; $p = "$vol\log.txt"; $lines = 0
    Remove-Item $p -EA SilentlyContinue
    while ((Get-Date) -lt $deadline) {
        $f = [IO.FileStream]::new($p, [IO.FileMode]::Append, [IO.FileAccess]::Write, [IO.FileShare]::Read, [int]4096, [IO.FileOptions]::WriteThrough)
        $w = New-Object IO.StreamWriter($f)
        foreach ($i in 0..199) { $w.WriteLine("line $lines"); $lines++; if ($i %% 20 -eq 0) { $w.Flush(); $f.Flush($true) } }
        $w.Close()
        $got = [IO.File]::ReadAllLines($p)
        if ($got.Count -ne $lines -or $got[$lines - 1] -ne "line $($lines - 1)") { $err++; "append ${n}: $($got.Count) lines, $lines expected" }
        if ($lines -ge 100000) { Remove-Item $p; $lines = 0 }
        $n++
    }
    "SOAK append rounds=$n errors=$err"
}
$jobs = @(
    (Start-Job $tree -ArgumentList $vol, $src, $deadline),
    (Start-Job $bigjob -ArgumentList $vol, $big, $deadline),
    (Start-Job $churn -ArgumentList $vol, $deadline),
    (Start-Job $append -ArgumentList $vol, $deadline))
$jobs | Wait-Job | Out-Null
foreach ($j in $jobs) { Receive-Job $j 2>&1 | ForEach-Object { "$_" } }
$jobs | Remove-Job
Remove-Item -Recurse -Force $src, $big
`, vol, minutes), time.Duration(minutes+30)*time.Minute)
	out := r.Stdout + r.Stderr
	c.Logf("soak output:\n%s", report.Tail(out, 4000))
	found := soakResult.FindAllStringSubmatch(out, -1)
	c.Expect(len(found) == 4, "soak: %d of the 4 jobs reported:\n%s", len(found), report.Tail(out, 3000))
	for _, m := range found {
		rounds, _ := strconv.Atoi(m[2])
		c.Expect(rounds > 0 && m[3] == "0", "soak job %s: %s rounds, %s errors:\n%s", m[1], m[2], m[3], report.Tail(out, 3000))
	}
	c.Expect(!strings.Contains(out, "Exception"), "soak: a job failed:\n%s", report.Tail(out, 3000))

	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()
}
