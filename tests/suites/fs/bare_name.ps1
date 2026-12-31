# Gives the file $Dir\old.txt a second name, and then a new name, with requests that contain nothing but the name.
# These work within the file's directory. Prints the status of each.
param([string]$Dir)

Add-Type @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;

public static class BareName {
    [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFile(string name, uint access, uint share, IntPtr security, uint how, uint flags, IntPtr template);
    [DllImport("ntdll")]
    static extern int NtSetInformationFile(SafeFileHandle file, IntPtr[] iosb, byte[] info, int length, int type);

    public static void Set(string file, string name, int type, bool replace) {
        // FILE_RENAME_INFORMATION and FILE_LINK_INFORMATION: ReplaceIfExists, RootDirectory, FileNameLength, FileName
        byte[] text = Encoding.Unicode.GetBytes(name), info = new byte[20 + text.Length + 4];

        info[0] = (byte)(replace ? 1 : 0);
        BitConverter.GetBytes(text.Length).CopyTo(info, 16);
        text.CopyTo(info, 20);

        using (var f = CreateFile(file, 0x00110000, 7, IntPtr.Zero, 3, 0, IntPtr.Zero)) {
            if (f.IsInvalid)
                throw new Win32Exception();

            Console.WriteLine("{0} {1:X8}", name, NtSetInformationFile(f, new IntPtr[2], info, info.Length, type));
        }
    }
}
'@

$rename = 10
$link = 11

[IO.File]::WriteAllText("$Dir\old.txt", 'old')
[IO.File]::WriteAllText("$Dir\taken.txt", 'taken')
[BareName]::Set("$Dir\old.txt", 'link.txt', $link, $false)
[BareName]::Set("$Dir\old.txt", 'taken.txt', $link, $false)
[BareName]::Set("$Dir\old.txt", 'taken.txt', $link, $true)
[BareName]::Set("$Dir\old.txt", 'new.txt', $rename, $false)
[BareName]::Set("$Dir\new.txt", 'link.txt', $rename, $false)
Get-ChildItem $Dir | Sort-Object Name | ForEach-Object { "$($_.Name)=$([IO.File]::ReadAllText($_.FullName))" }
