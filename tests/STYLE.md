# Code style of the test harness

The rules come from a review of another Go project of the same author. What it does everywhere is a rule here. Where it isn't consistent the more frequent form counts.

## Spacing

A function reads as a list of steps with a blank line between them.

- Assignments and declarations that belong together stay together. So do calls.
- A blank line goes between an assignment and a call.
- A blank line goes before and after every `if`, `for`, `switch`, `select` and `defer`, also between `x, err := f()` and its `if err != nil`.
- A blank line goes before `return`, `break` and `continue` unless they are alone in their block.
- A blank line follows every statement that takes several lines.
- `mu.Lock()` and its `defer mu.Unlock()` stay together.
- There is no blank line at the start or the end of a block or between the cases of a `switch`.

```go
remote, err := fetch(host)

if err != nil {
	return nil, err
}

defer remote.Close()

return read(remote)
```

## Functions

- One function does one thing. Most have fewer than 30 lines. Over 50 lines is a reason to split.
- Errors and special cases leave early. The normal case isn't indented. There is no `else` after a `return`.
- The exported functions of a file come first, then the helpers in the order in which they are used.
- Results have no names and every `return` says what it returns.
- A function with a body has it on lines of its own, however short it is. A literal that is only a condition may stay on one line.
- A step with a purpose of its own is a function with a name, not a block with a comment above it.

## Names

- Functions start with a verb: `loadCertificate`, `createTemplate`, `normalizeURL`. A constructor is `NewServer`. A function that only answers a question may be the question: `hasPort`.
- Words are written out: `statusCode`, `contentType`, `serialNumber`. The usual short names stay: `err`, `ok`, `i`, `n`, `ctx`, `cfg`, `conn`, `buf` and one letter for the receiver.
- The constants of a type begin with its name: `EncodingGzip`, `ActionKeep`.

## Files and packages

- A package has one subject. Each of its files has one part of it, named after that part. Small helpers of a package are in its `util.go`.
- Imports are in two groups: the standard library, then the rest.
- A type comes before its constructor and its methods. Literals of structs name their fields. With more than two fields each has a line.
- `main` reads the configuration, builds what it needs and starts it. Everything else is in packages or in other files.

## Errors and messages

- An error that goes up says what failed: `fmt.Errorf("failed to load certificate: %w", err)`.
- Whoever handles an error logs it or returns it, not both.

## Comments

The reference has none: names and small functions carry the meaning. Tests need some more, as many of them exist because of a bug that the code can't tell about.

- A comment says why, never what.
- What a test proves, which bug it found and which behaviour of Windows it works around stays written down.
- A comment that explains a name is a reason for a better name.

## Other languages

The C tools, PowerShell scripts and shell scripts follow the same rules for spacing, early returns and names as far as the language allows.

- C: nothing that changes something or draws a random number stands within a macro such as `min`, which may evaluate it twice.
- PowerShell: functions have the form `Verb-Noun`, and what a script prints for the Go test is described at its top.
- PowerShell: a program that writes to stderr runs with `$ErrorActionPreference = 'Continue'`, or its first line there is an exception.
- Shell: scripts start with `set -euo pipefail`, functions have `local` variables, and `rm -rf` gets `"${folder:?}/..."`, never a variable that may be empty.
