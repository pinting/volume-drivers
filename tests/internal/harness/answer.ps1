# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Runs a program with a console of its own and types an answer for it. Prints its output and "RC=" with its exit
# code. Programs that ask before they do something dangerous don't accept an answer from a pipe.
param([string]$Program, [string]$Arguments, [string]$Answer)

Add-Type @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

public static class Typing {
    [StructLayout(LayoutKind.Sequential)] struct Security { public int Length; public IntPtr Descriptor; public int Inherit; }
    [StructLayout(LayoutKind.Explicit, CharSet = CharSet.Unicode)] struct Input {
        [FieldOffset(0)] public ushort Type;
        [FieldOffset(4)] public int Down;
        [FieldOffset(8)] public ushort Repeat;
        [FieldOffset(10)] public ushort Key;
        [FieldOffset(12)] public ushort Scan;
        [FieldOffset(14)] public char Char;
        [FieldOffset(16)] public uint State;
    }

    [DllImport("kernel32.dll")] static extern bool FreeConsole();
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool AllocConsole();
    [DllImport("kernel32.dll")] static extern bool SetStdHandle(int which, IntPtr h);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern IntPtr CreateFileW(string name, uint access, int share, ref Security security, int disposition, int flags, IntPtr template);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern bool WriteConsoleInputW(IntPtr h, Input[] records, int count, out int written);

    static void Check(bool worked) {
        if (!worked) throw new Win32Exception();
    }

    public static string Run(string program, string arguments, string answer) {
        FreeConsole();
        Check(AllocConsole());

        var security = new Security { Length = Marshal.SizeOf(typeof(Security)), Inherit = 1 };
        var console = CreateFileW("CONIN$", 0xC0000000, 3, ref security, 3, 0, IntPtr.Zero);

        Check(console != new IntPtr(-1));
        SetStdHandle(-10, console);

        var keys = new Input[answer.Length * 2];
        int written;

        for (int i = 0; i < keys.Length; i++) {
            char c = answer[i / 2];
            keys[i] = new Input { Type = 1, Down = 1 - i % 2, Repeat = 1, Key = c == '\r' ? (ushort)13 : (ushort)0, Char = c };
        }

        Check(WriteConsoleInputW(console, keys, keys.Length, out written));

        var start = new ProcessStartInfo(program, arguments) {
            UseShellExecute = false, RedirectStandardOutput = true, RedirectStandardError = true
        };

        using (var p = Process.Start(start)) {
            var errors = p.StandardError.ReadToEndAsync();
            string output = p.StandardOutput.ReadToEnd();

            p.WaitForExit();

            return output + errors.Result + "\nRC=" + p.ExitCode;
        }
    }
}
'@

[Typing]::Run($Program, $Arguments, $Answer + "`r")
