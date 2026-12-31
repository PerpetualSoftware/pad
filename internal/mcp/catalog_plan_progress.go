package mcp

import "context"

var padPlanProgressTool = ToolDef{
	Name: "pad_plan_progress",
	Description: `Read-only progress of one plan, or of any item with children: tasks in the order their blockers allow, backing the plan progress view.

Actions:
  show — Progress, status counts, tasks grouped in waves, blockers and
    reference documents. A task's wave follows the last task in the plan that
    blocks it. Canceled tasks are listed but not counted in progress.
    Required: workspace, ref.`,
	Schema: ToolSchema{Workspace: true, Params: []ParamDef{
		{Name: "ref", Type: "string", Description: "Ref of the plan or other parent item, e.g. PLAN-7. Required."},
	}},
	Actions: map[string]ActionFn{"show": planProgressAction("show")},
}

func planProgressAction(action string) ActionFn {
	return func(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
		// Like boardAction: no CLI command exists, so attach the resolved input
		// here and route through the HTTP specialRoutes.
		ctx = WithDispatchInput(ctx, mergeDispatchInput(input, env.Workspace.ResolveDefault(), env.RootFlags))
		return env.Dispatcher.Dispatch(ctx, []string{"plan-progress", action}, nil)
	}
}
