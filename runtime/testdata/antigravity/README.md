# Antigravity hook captures

Payloads recorded from a live `agy` 1.5.19 run (`agy -p --mode accept-edits`,
model `gemini-3.8-flash-low`, a prompt asking for one file write), one file per
hook invocation. The recorder dumped stdin verbatim. The only edit is a path
rewrite: the working directory became `/work/project` and the home directory
`/home/user`. Keys are re-sorted for diffing.

Do not hand-edit these to make a test pass. Re-capture instead.

`PreToolUse-run_command.json` comes from a second run of the same version and
model that asked for one shell command. Headless mode auto-denied the
`command` permission after this hook fired.

`PreToolUse-send_input.json` comes from a third run that started `cat` with
`run_command` (allowed by a `--settings` rule for `command(cat)`) and sent it a
line; the call is `manage_task` with `Action: send_input`.

`PreToolUse-read_file.json` and `PreToolUse-edit_file.json` come from a fourth
run that asked for a read, an edit, a listing, a search and a glob with file
tools. Only the read and the edit produced calls: the model reported that no
list, search or glob tool was declared headless.
