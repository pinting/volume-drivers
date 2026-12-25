// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

// fsxChanges: MinGW-w64 has getopt_long and its own name for _crt_signal_t; UCRT's internal errno
// mapping isn't exported (only error messages use it).
var fsxChanges = [][2]string{
	{
		"(_crt_signal_t)func",
		"(__p_sig_fn_t)func",
	},
	{
		"\tvoid __cdecl __acrt_errno_map_os_error(unsigned long const oserrno);\n" +
			"\t__acrt_errno_map_os_error(0 == err ? GetLastError() : err);",
		"\t(void)err;\n\terrno = EIO;",
	},
	{
		"static inline int getopt_long(int argc, char **argv, char *optstring,\n" +
			"    const struct option *longopts, int *longindex)\n{\n    return getopt(argc, argv, optstring);\n}\n",
		"",
	},
}

func patchFsx(text string) (string, error) {
	for _, change := range fsxChanges {
		changed, err := replaceOnce(text, change[0], change[1])

		if err != nil {
			return "", err
		}

		text = changed
	}

	return text, nil
}
