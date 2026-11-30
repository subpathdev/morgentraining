package mcpapi

import (
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tools holds the tool handlers. Each one maps its input to a domain call and
// the result back to wire types.
type tools struct {
	svc Domain
	log *slog.Logger
}

// addTool registers a tool with the schemas of its wire types (see schemaFor).
// The SDK validates every input against InputSchema before the handler runs,
// and every output against OutputSchema before it is sent.
func addTool[In, Out any](srv *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	tool.InputSchema = schemaFor[In]()
	tool.OutputSchema = schemaFor[Out]()
	mcp.AddTool(srv, tool, h)
}

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true}
}

// writes: saving the same input twice changes nothing the second time, and
// nothing is deleted.
func writes(title string) *mcp.ToolAnnotations {
	no := false
	return &mcp.ToolAnnotations{Title: title, IdempotentHint: true, DestructiveHint: &no}
}

func (t *tools) register(srv *mcp.Server) {
	no := false
	addTool(srv, &mcp.Tool{
		Name:        "list_people",
		Description: "Lists everyone who trains, with their language and the plan they follow on the day.",
		Annotations: readOnly("People"),
	}, t.listPeople)
	addTool(srv, &mcp.Tool{
		Name: "update_person",
		Description: "Adds a person or changes their name, language or plan. An unknown key adds the person. " +
			"A changed plan applies from today; earlier days keep the plan they had. Nobody is deleted.",
		Annotations: writes("Add or change a person"),
	}, t.updatePerson)
	addTool(srv, &mcp.Tool{
		Name:        "list_plans",
		Description: "Lists all plans with their newest version and total length in seconds.",
		Annotations: readOnly("Plans"),
	}, t.listPlans)
	addTool(srv, &mcp.Tool{
		Name: "get_plan",
		Description: "Returns the newest version of a plan in the form update_plan takes, with all languages " +
			"and the exercises it uses. To change a plan, change this and send it to update_plan.",
		Annotations: readOnly("Plan"),
	}, t.getPlan)
	addTool(srv, &mcp.Tool{
		Name: "update_plan",
		Description: "Creates a plan or saves a new version of it. Send the whole plan (as from get_plan). " +
			"Content that differs from the newest version is saved as a new version; unchanged content saves nothing. " +
			"exercises add to or update the library shared by all plans. An invalid plan is rejected with all its problems, and nothing is saved.",
		Annotations: writes("Save a plan"),
	}, t.updatePlan)
	addTool(srv, &mcp.Tool{
		Name:        "list_exercises",
		Description: "Lists the exercise library shared by all plans, with names and cues in all languages.",
		Annotations: readOnly("Exercises"),
	}, t.listExercises)
	addTool(srv, &mcp.Tool{
		Name: "today_plan",
		Description: "Returns what a person trains on a day: the newest version of their plan, with texts in their language, " +
			"and their stats. plan.versionId is what log_round needs.",
		Annotations: readOnly("Today's plan"),
	}, t.todayPlan)
	addTool(srv, &mcp.Tool{
		Name: "log_round",
		Description: "Records a finished round for a person and returns their stats as of the round's day. " +
			"Several rounds on one day are allowed; the streak counts days with at least one completed round.",
		Annotations: &mcp.ToolAnnotations{Title: "Record a round", DestructiveHint: &no},
	}, t.logRound)
	addTool(srv, &mcp.Tool{
		Name:        "streak",
		Description: "Returns a person's streak (days in a row with a completed round), total days and whether the day is done.",
		Annotations: readOnly("Streak"),
	}, t.streak)
}

func (t *tools) listPeople(ctx context.Context, _ *mcp.CallToolRequest, in dayInput) (*mcp.CallToolResult, peopleOutput, error) {
	day, err := in.Date.day(t.svc.Today())
	if err != nil {
		return nil, peopleOutput{}, err
	}
	roster, err := t.svc.Roster(ctx, day)
	if err != nil {
		return nil, peopleOutput{}, t.toolError("list_people", err)
	}
	out := peopleOutput{People: make([]person, len(roster))}
	for i, pp := range roster {
		out.People[i] = toPerson(pp.Person, pp.PlanKey)
	}
	return nil, out, nil
}

func (t *tools) updatePerson(ctx context.Context, _ *mcp.CallToolRequest, in personInput) (*mcp.CallToolResult, personSaved, error) {
	p := in.toDomain()
	created, err := t.svc.SavePerson(ctx, p)
	if err != nil {
		return nil, personSaved{}, t.toolError("update_person", err)
	}
	return nil, personSaved{Person: toPerson(p.Person, p.Plan), Created: created}, nil
}

func (t *tools) listPlans(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, plansOutput, error) {
	plans, err := t.svc.Plans(ctx)
	if err != nil {
		return nil, plansOutput{}, t.toolError("list_plans", err)
	}
	out := plansOutput{Plans: make([]planSummary, len(plans))}
	for i, pv := range plans {
		out.Plans[i] = toPlanSummary(pv)
	}
	return nil, out, nil
}

func (t *tools) getPlan(ctx context.Context, _ *mcp.CallToolRequest, in planKeyInput) (*mcp.CallToolResult, planOutput, error) {
	pv, err := t.svc.Plan(ctx, string(in.Key))
	if err != nil {
		return nil, planOutput{}, t.toolError("get_plan", err)
	}
	return nil, toPlanOutput(pv), nil
}

func (t *tools) updatePlan(ctx context.Context, _ *mcp.CallToolRequest, in planUpdateInput) (*mcp.CallToolResult, planSaved, error) {
	res, err := t.svc.ImportPlan(ctx, in.toDomain())
	if err != nil {
		return nil, planSaved{}, t.toolError("update_plan", err)
	}
	return nil, planSaved{Key: res.PlanKey, Version: res.Version, Changed: res.Created, Created: res.Created && res.Version == 1}, nil
}

func (t *tools) listExercises(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, exercisesOutput, error) {
	ex, err := t.svc.Exercises(ctx)
	if err != nil {
		return nil, exercisesOutput{}, t.toolError("list_exercises", err)
	}
	out := exercisesOutput{Exercises: make([]exerciseDoc, len(ex))}
	for i, e := range ex {
		out.Exercises[i] = toExerciseDoc(e)
	}
	return nil, out, nil
}

func (t *tools) todayPlan(ctx context.Context, _ *mcp.CallToolRequest, in personKeyInput) (*mcp.CallToolResult, sessionOutput, error) {
	day, err := in.Date.day(t.svc.Today())
	if err != nil {
		return nil, sessionOutput{}, err
	}
	sess, err := t.svc.Session(ctx, string(in.Person), day)
	if err != nil {
		return nil, sessionOutput{}, t.toolError("today_plan", err)
	}
	return nil, toSession(sess), nil
}

func (t *tools) logRound(ctx context.Context, _ *mcp.CallToolRequest, in roundInput) (*mcp.CallToolResult, statsOutput, error) {
	round, err := in.toDomain()
	if err != nil {
		return nil, statsOutput{}, err
	}
	st, err := t.svc.RecordRound(ctx, string(in.Person), round)
	if err != nil {
		return nil, statsOutput{}, t.toolError("log_round", err)
	}
	return nil, toStats(st), nil
}

func (t *tools) streak(ctx context.Context, _ *mcp.CallToolRequest, in personKeyInput) (*mcp.CallToolResult, statsOutput, error) {
	day, err := in.Date.day(t.svc.Today())
	if err != nil {
		return nil, statsOutput{}, err
	}
	st, err := t.svc.Stats(ctx, string(in.Person), day)
	if err != nil {
		return nil, statsOutput{}, t.toolError("streak", err)
	}
	return nil, toStats(st), nil
}
