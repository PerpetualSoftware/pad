## MCP Apps (this connection only)

- This connection adds `pad_board` and `pad_plan_progress`, read-only resource × action tools. The tool counts above become fourteen resource × action tools plus `pad_set_workspace`: fifteen tools total. Pass `action` to `pad_board` and `pad_plan_progress` as to the other resource × action tools.
- `pad_item` results render as editable cards.
- `pad_board` show opens a live board of a collection; changes keeps it current. Both actions are read-only.
- `pad_plan_progress` show opens the progress of one plan, or of any item with children: tasks in waves by blocker, status counts and reference documents. Read-only.
- The views write only title and select fields.
