// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package agent

import "testing"

func TestCleanCLIXML(t *testing.T) {
	const (
		progress = `<Objs Version="1.1.0.1"><Obj S="progress" RefId="0"><I64 N="SourceId">1</I64></Obj></Objs>`
		failure  = `<Objs Version="1.1.0.1"><S S="Error">it &lt;failed&gt;_x000D__x000A_</S><S S="Error">twice</S></Objs>`
	)

	for stream, want := range map[string]string{
		"plain text\n":                                       "plain text\n",
		"#< CLIXML\r\n" + progress:                           "",
		"#< CLIXML\r\n" + failure:                            "it <failed>\r\ntwice",
		"#< CLIXML\r\nof a program\r\n" + progress:           "of a program",
		"of a program\r\n#< CLIXML\r\n" + failure:            "of a program\r\n\r\nit <failed>\r\ntwice",
		"#< CLIXML\r\nended\r\n" + failure[:len(failure)-20]: "ended\r\nit <failed>",
	} {
		if text := cleanCLIXML(stream); text != want {
			t.Errorf("%q became %q, not %q", stream, text, want)
		}
	}
}
