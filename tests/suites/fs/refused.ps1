# Writes 48 MiB through the cache to a disk that refuses all writes and forces them to the disk, while another
# file gets written to as well. Prints how long this took, and the longest wait for the other file.
param([string]$Root)

Add-Type @'
using System;
using System.Diagnostics;
using System.IO;
using System.Threading;

public static class Refused {
    static string Try(Action what) {
        try { what(); return "fine"; } catch (Exception e) { return e.GetBaseException().GetType().Name; }
    }

    public static void Run(string root) {
        bool stop = false;
        long longest = 0;
        int done = 0;
        string last = "";

        var other = new Thread(() => {
            while (!Volatile.Read(ref stop)) {
                var one = Stopwatch.StartNew();

                last = Try(() => {
                    using (var f = new FileStream(root + "other.bin", FileMode.Open, FileAccess.Write, FileShare.ReadWrite))
                        f.Write(new byte[5000], 0, 5000);
                });
                longest = Math.Max(longest, one.ElapsedMilliseconds);
                done++;
                Thread.Sleep(50);
            }
        });
        var big = new FileStream(root + "big.bin", FileMode.Open, FileAccess.Write, FileShare.ReadWrite, 1);
        var data = new byte[1 << 20];

        new Random(1).NextBytes(data);
        other.Start();

        var all = Stopwatch.StartNew();
        string written = Try(() => { for (int i = 0; i < 48; i++) big.Write(data, 0, data.Length); });

        long writing = all.ElapsedMilliseconds;
        string flushed = Try(() => big.Flush(true));

        Console.WriteLine("REFUSED all={0} ms ({3} ms for writing), write: {1}, flush: {2}", all.ElapsedMilliseconds, written, flushed, writing);
        Volatile.Write(ref stop, true);
        other.Join();
        Console.WriteLine("OTHER longest={0} ms, {1} writes, last: {2}", longest, done, last);
        Try(() => big.Dispose());
    }
}
'@
[Refused]::Run($Root)
