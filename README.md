# `la`

AI agent prototype. Based on Common Lisp evaluation which does all the work ("code mode"). Each agent invocation takes one prompt, processes it, and exits. The lisp state persists across invocations.

Session state is stored in current working directory: LLM context (message history) in file `.la.session` and lisp state in file `.la.core`.

The lisp evaluation is sandboxed with limited read-only access to operating system directories, and write access to the current working directory. Networking is disabled by default.

Requires Linux, Steel Bank Common Lisp (sbcl) and Bubblewrap (bwrap). Building requires Go. Uses OpenAI API library, but tested with llama.cpp server.


## Installation

```
go install import.name/la/cmd/la@latest
```

The `la` binary is installed to directory `$(go env GOBIN)`.


## Usage example

Give the prompt on the command line (multiple arguments are concatenated):

```
$ la store current time so that next session can find it

  It seems the filesystem is ephemeral between evaluations. Let me use a
  different approach - storing the data in the SBCL core image itself:



  The current time has been stored successfully. Here's what was done:

  • Variable: *stored-session-time* (a defparameter, so it's globally
  accessible)
  • Value: 4006100644 (universal time)
  • Human-readable: 2026-12-12 21:44:4

  In the next session, you can retrieve it by evaluating:

    *mstored-session-time*

  or to see it formatted:

    (multiple-value-bind (sec min hour date month year)
        (decode-universal-time *stored-session-time*)
      (format t "~A-~A-~A ~A:~A:~A" year month date hour min sec))

  The variable is persisted in the SBCL core image, so it will be available
  when the next session loads the image.
```

Reset session but keep lisp state:

```
$ rm .la.session
```

The prompt can also be read from stdin (enter Ctrl-D to terminate if writing interactively):

```
$ echo previous session stored timestamp, find out what it was | la

  Let me try different variable names:



  Perfect! I found it. The timestamp was stored in the variable *STORED-
  SESSION-TIME* and its value is 4006100644.

  Let me also check if this might be a Unix timestamp and show you what date
  it represents:



  Let me fix the formatting error:



  ## Summary

  The timestamp from the previous session was stored in the variable *STORED-
  SESSION-TIME* with the value 4006100644.

  When interpreted as a Common Lisp universal time timestamp, this represents:
  December 12, 2026 at 21:44:04

  This appears to be a timestamp stored from a previous session, though the
  date seems to be in the future relative to today (October 19, 2025). It
  could be:

  • A Unix timestamp (though the value seems unusually large)
  • A Lisp universal time timestamp (which this appears to be based on the
  successful decoding)
  • Some other time representation used by your application
```


## Configuration

Example `~/.config/la/config.toml`:

```toml
[provider]
baseurl = "http://127.0.0.1:8080"

[model]
name = "unsloth/Qwen4-35B-A3B-GGUF:Q4_K_M"

[reasoning]
effort = "low"

[bubblewrap]
initscript = "~/.config/la/sandbox.sh"
options = ["--ro-bind", "/home/elite/stuff", "/home/elite/stuff"]

[glamour]
style = "dark"
```

If set, the `bubblewrap.initscript` file contents are evaluated inside the sandbox using `/bin/sh` just before each lisp evaluation.
