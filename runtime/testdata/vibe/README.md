# Vibe hook captures

Payloads recorded from live headless `vibe` 3.1.5 runs (`vibe --trust -p`,
model `mistral-large-4-0`), one file per hook invocation, with a project
`.vibe/hooks.toml` that registered a recorder for every hook type. The recorder
saved stdin verbatim. The only edit is a path rewrite: the working directory
became `/work/project` and the home directory `/home/user`. Keys are re-sorted
for diffing.

Do not hand-edit these to make a test pass. Re-capture instead.

The first run asked for one file write and a read. A second run asked for a
shell command, an edit and a background process, and produced the `bash`,
`edit` and `process.start` calls. `notification` also fires and has no
canonical event, so it is not kept; `session_end` is kept to test that an
unmapped event fails to decode.

Seen live: a `pre_tool` reply of `{"decision":"deny","reason":...}` refuses the
call and the model receives the reason. The other replies (`pre_agent`,
`post_agent` and `post_llm` denies, `additional_context`) follow the hook
reference in Vibe's built-in `vibe` skill and have not been exercised live.
