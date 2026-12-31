# Overwrites a file through the cache, closes it, and immediately locks its volume. Prints the error of the lock
# (0 if it worked). If the lock works, it's released again. If there's a target, the file replaces that instead.
param([string]$File, [string]$Source, [string]$Letter, [int]$Write, [string]$Target)

Add-Type @'
using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class Unsaved {
    [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFile(string name, uint access, uint share, IntPtr security, uint how, uint flags, IntPtr template);
    [DllImport("kernel32", SetLastError = true)]
    static extern bool DeviceIoControl(SafeFileHandle device, uint code, IntPtr input, int inputSize, IntPtr output, int outputSize, out int got, IntPtr overlapped);

    [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool MoveFileEx(string from, string to, uint flags);

    const uint Lock = 0x90018, Unlock = 0x9001C, ReplaceExisting = 1;

    static void Overwrite(string file, byte[] data) {
        using (var f = new FileStream(file, FileMode.Open, FileAccess.Write, FileShare.ReadWrite))
            f.Write(data, 0, data.Length);
    }

    public static void Replace(string file, string source, string target) {
        Overwrite(file, File.ReadAllBytes(source));
        Console.WriteLine("REPLACE {0}", MoveFileEx(file, target, ReplaceExisting) ? 0 : Marshal.GetLastWin32Error());
    }

    public static void Run(string file, string source, string letter, bool write) {
        byte[] data = File.ReadAllBytes(source);
        int got, error;

        using (var volume = CreateFile(@"\\.\" + letter + ":", 0xC0000000, 3, IntPtr.Zero, 3, 0, IntPtr.Zero)) {
            if (volume.IsInvalid)
                throw new Win32Exception();

            if (write)
                Overwrite(file, data);

            error = DeviceIoControl(volume, Lock, IntPtr.Zero, 0, IntPtr.Zero, 0, out got, IntPtr.Zero) ? 0 : Marshal.GetLastWin32Error();

            if (error == 0)
                DeviceIoControl(volume, Unlock, IntPtr.Zero, 0, IntPtr.Zero, 0, out got, IntPtr.Zero);
        }

        Console.WriteLine("LOCK {0}", error);
    }
}
'@

if ($Target) {
    [Unsaved]::Replace($File, $Source, $Target)
} else {
    [Unsaved]::Run($File, $Source, $Letter, $Write -ne 0)
}
