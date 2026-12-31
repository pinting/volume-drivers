# Creates files in $Dir by the longest names that a request can have, relative to a handle of the directory. These
# all have to fail. Prints the status of each kind.
param([string]$Dir)

Add-Type @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class LongName {
    [StructLayout(LayoutKind.Sequential)]
    struct UnicodeString {
        public ushort Length, MaximumLength;
        public IntPtr Buffer;
    }

    [StructLayout(LayoutKind.Sequential)]
    struct ObjectAttributes {
        public int Length;
        public IntPtr RootDirectory, ObjectName;
        public uint Attributes;
        public IntPtr SecurityDescriptor, SecurityQualityOfService;
    }

    [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFile(string name, uint access, uint share, IntPtr security, uint how, uint flags, IntPtr template);
    [DllImport("ntdll")]
    static extern uint NtCreateFile(out IntPtr file, uint access, ref ObjectAttributes attributes, IntPtr[] iosb, IntPtr size,
                                    uint fileAttributes, uint share, uint disposition, uint options, IntPtr ea, uint eaLength);
    [DllImport("ntdll")]
    static extern uint NtClose(IntPtr handle);

    public static uint Create(string dir, string name, uint disposition, uint options) {
        IntPtr text = Marshal.StringToHGlobalUni(name), us = Marshal.AllocHGlobal(Marshal.SizeOf(typeof(UnicodeString)));

        try {
            using (var root = CreateFile(dir, 0x80000000, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
                if (root.IsInvalid)
                    throw new Win32Exception();

                var s = new UnicodeString { Length = (ushort)(name.Length * 2), MaximumLength = (ushort)(name.Length * 2), Buffer = text };
                var attributes = new ObjectAttributes();
                IntPtr file;

                Marshal.StructureToPtr(s, us, false);
                attributes.Length = Marshal.SizeOf(attributes);
                attributes.RootDirectory = root.DangerousGetHandle();
                attributes.ObjectName = us;
                attributes.Attributes = 0x40;

                uint status = NtCreateFile(out file, 0x00120116, ref attributes, new IntPtr[2], IntPtr.Zero, 0x80, 7, disposition,
                                           options | 0x20, IntPtr.Zero, 0);

                if (status == 0)
                    NtClose(file);

                return status;
            }
        } finally {
            Marshal.FreeHGlobal(us);
            Marshal.FreeHGlobal(text);
        }
    }
}
'@

$create = 2
$openIf = 3
$longest = 32767

[IO.File]::WriteAllText("$Dir\file", 'text')
[void][IO.Directory]::CreateDirectory("$Dir\folder")

foreach ($start in '', 'new:', 'file:', 'folder:', 'folder\', 'folder\new:', 'none\') {
    foreach ($end in '', ':$DATA', '\') {
        $statuses = foreach ($length in $longest, ($longest - 1), ($longest - 2)) {
            $name = $start + 'x' * ($length - $start.Length - $end.Length) + $end

            foreach ($disposition in $create, $openIf) {
                foreach ($options in 0, 1) { # 1 is for directories
                    '{0:X8}' -f [LongName]::Create($Dir, $name, $disposition, $options)
                }
            }
        }

        "$start...$end $(($statuses | Sort-Object -Unique) -join ' ')"
    }
}

'left: ' + ((Get-ChildItem $Dir -Recurse | Sort-Object Name | ForEach-Object Name) -join ' ')
