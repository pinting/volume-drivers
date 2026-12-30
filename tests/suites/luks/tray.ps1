# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Waits up to 90 seconds for the icon of WinLUKS on the taskbar. Exit codes: 0 it is there, 1 the program isn't
# running, 2 it has no icon, 3 it doesn't run as administrator.
Add-Type @'
using System;
using System.Runtime.InteropServices;

public static class Tray {
    // NOTIFYICONDATAW, of which we only need the first members
    [StructLayout(LayoutKind.Sequential, Size = 976)] struct Icon { public int Size; public IntPtr Window; public uint Id; public uint Flags; }

    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr FindWindowW(string name, string title);
    [DllImport("user32.dll")] static extern int GetWindowThreadProcessId(IntPtr window, out int process);
    [DllImport("shell32.dll")] static extern bool Shell_NotifyIconW(int what, ref Icon icon);
    [DllImport("kernel32.dll")] static extern IntPtr OpenProcess(int access, bool inherit, int process);
    [DllImport("advapi32.dll")] static extern bool OpenProcessToken(IntPtr process, int access, out IntPtr token);
    [DllImport("advapi32.dll")] static extern bool GetTokenInformation(IntPtr token, int what, out int value, int size, out int needed);

    public static int Check() {
        var window = FindWindowW("WinLuksTrayWnd", null);

        if (window == IntPtr.Zero) return 1;

        var icon = new Icon { Size = Marshal.SizeOf(typeof(Icon)), Window = window, Id = 1 };

        // Changing nothing about the icon only works if there is one. Shell_NotifyIconGetRect wouldn't find
        // those that Windows 11 hides behind the arrow.
        if (!Shell_NotifyIconW(1, ref icon)) return 2;

        int process, elevated, needed;
        IntPtr token;

        GetWindowThreadProcessId(window, out process);

        return OpenProcessToken(OpenProcess(0x1000, false, process), 8, out token) &&
               GetTokenInformation(token, 20, out elevated, 4, out needed) && elevated != 0 ? 0 : 3;
    }
}
'@

for ($i = 0; $i -lt 90; $i++) {
    $result = [Tray]::Check()

    if ($result -eq 0) { break }

    Start-Sleep 1
}

exit $result
