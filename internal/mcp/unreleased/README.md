# Unreleased MCP changes

Every change to the MCP tool surface adds one file here, `<name>.md`, named after the issue or the change. Do not pick a version number: `make mcp-release` turns the notes into a section of `docs/mcp-changelog.md` and raises the number once per release.

```
kind: behavior

The `content_write_unguarded` refusal now applies to every stdio call, whether
or not the CLI names an agent. No tool name, action or parameter moved. (BUG-5393)
```

| Kind | Use it for | New number at release |
|---|---|---|
| `breaking` | a name, action, parameter or result removed, renamed or newly refused | yes |
| `behavior` | same shape, but a correct caller sees a different outcome | yes |
| `additive` | new tool, action or parameter | yes |
| `none` | wording, optional result keys, a fix that makes the behavior match its description | no |

CI asks for a note when the golden files in `cmd/pad/testdata/mcp_wire/` change. It cannot see a behavior change that leaves them alone; that needs a note too.

To revert an unreleased change, delete its note. To revert a released one, add a new note.
