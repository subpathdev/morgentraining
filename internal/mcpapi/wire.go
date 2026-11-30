package mcpapi

import (
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
)

// Wire types: the JSON the tools take and return. They are this package's own
// types and are mapped to and from the training domain in mapping.go, like
// package oapi for the REST API. Their JSON schemas are what tools/list
// publishes (snapshot in api/mcp-tools.json).
//
// key, date, language, seconds, kind and text are unexported named types only so
// that their schemas carry a pattern, range or enum. They never leave this
// package, and the domain checks the same rules again.
type (
	key      string
	date     string
	language string
	seconds  int
	kind     string
	text     map[string]string
)

// schemaFor infers the JSON schema of T with the schemas of the types above,
// and makes arrays and maps non-nullable (the mapping never sends null).
func schemaFor[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: typeSchemas()})
	if err != nil {
		panic(err) // the wire types are fixed; a test covers every tool
	}
	notNull(s)
	return s
}

func typeSchemas() map[reflect.Type]*jsonschema.Schema {
	lo, hi := 1.0, 3600.0
	return map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[key]():      {Type: "string", Pattern: `^[a-z0-9_-]{1,64}$`},
		reflect.TypeFor[date]():     {Type: "string", Format: "date", Pattern: `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`},
		reflect.TypeFor[language](): {Type: "string", Pattern: `^[a-z]{2,3}$`},
		reflect.TypeFor[seconds]():  {Type: "integer", Minimum: &lo, Maximum: &hi},
		reflect.TypeFor[kind]():     {Type: "string", Enum: []any{"exercise", "rest", "breath"}},
		reflect.TypeFor[text]():     {Type: "object", AdditionalProperties: &jsonschema.Schema{Type: "string"}},
	}
}

func notNull(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if len(s.Types) == 2 && s.Types[0] == "null" {
		s.Type, s.Types = s.Types[1], nil
	}
	for _, p := range s.Properties {
		notNull(p)
	}
	notNull(s.Items)
	notNull(s.AdditionalProperties)
}

// ---- inputs ----

type noInput struct{}

type dayInput struct {
	Date date `json:"date,omitempty" jsonschema:"The day as YYYY-MM-DD. Defaults to today in the server's time zone."`
}

type personKeyInput struct {
	Person key  `json:"person" jsonschema:"The person's key, e.g. jan (see list_people)."`
	Date   date `json:"date,omitempty" jsonschema:"The person's local day as YYYY-MM-DD. Defaults to today in the server's time zone."`
}

type personInput struct {
	Key      key      `json:"key" jsonschema:"The person's key: lowercase letters, digits, - or _. An unknown key adds the person."`
	Name     string   `json:"name" jsonschema:"Display name."`
	Language language `json:"language" jsonschema:"Language code for texts, e.g. de or en. Texts fall back to German, then English."`
	Plan     key      `json:"plan" jsonschema:"Key of the plan the person follows from today (see list_plans)."`
}

type planKeyInput struct {
	Key key `json:"key" jsonschema:"The plan's key, e.g. morgen-5 (see list_plans)."`
}

type planUpdateInput struct {
	Key  key     `json:"key" jsonschema:"The plan's key. An unknown key creates the plan."`
	Plan planDoc `json:"plan" jsonschema:"The whole plan, as returned by get_plan."`
}

type roundInput struct {
	Person        key    `json:"person" jsonschema:"The person's key."`
	PlanVersionID int64  `json:"planVersionId" jsonschema:"plan.versionId from today_plan, the version the round was done with."`
	Date          date   `json:"date" jsonschema:"The person's local day as YYYY-MM-DD."`
	StartedAt     string `json:"startedAt,omitempty" jsonschema:"When the round was started, RFC 3339."`
	Completed     bool   `json:"completed" jsonschema:"True if the round ran to the end (steps may have been skipped)."`
	SkippedSteps  []int  `json:"skippedSteps,omitempty" jsonschema:"Positions of skipped steps, counted across all blocks from 0."`
}

// ---- outputs ----

type person struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Language string `json:"language"`
	Plan     string `json:"plan,omitempty" jsonschema:"Key of the plan the person follows on the day; missing if none."`
}

type peopleOutput struct {
	People []person `json:"people" jsonschema:"All people, in the order they were added."`
}

type personSaved struct {
	Person  person `json:"person"`
	Created bool   `json:"created" jsonschema:"True if the person was added, false if an existing person was updated."`
}

type planSummary struct {
	Key          string `json:"key"`
	Names        text   `json:"names" jsonschema:"The plan's name per language code."`
	Version      int    `json:"version" jsonschema:"The newest version."`
	TotalSeconds int    `json:"totalSeconds" jsonschema:"Sum of all steps of the newest version."`
}

type plansOutput struct {
	Plans []planSummary `json:"plans" jsonschema:"All plans, ordered by key."`
}

type planOutput struct {
	Key          string  `json:"key"`
	Version      int     `json:"version"`
	TotalSeconds int     `json:"totalSeconds"`
	Plan         planDoc `json:"plan" jsonschema:"The plan in the form update_plan takes, with all languages."`
}

type planDoc struct {
	Names     text          `json:"names" jsonschema:"The plan's name per language code, e.g. {\"de\": \"5 Minuten morgens\"}."`
	CreatedBy string        `json:"createdBy,omitempty" jsonschema:"Who made the plan. Only stored when the plan is created."`
	Exercises []exerciseDoc `json:"exercises,omitempty" jsonschema:"Exercises to add to or update in the shared library. Steps may also use exercises already in the library."`
	Blocks    []blockDoc    `json:"blocks" jsonschema:"At least one block."`
}

type exerciseDoc struct {
	Key      key             `json:"key"`
	Kind     kind            `json:"kind,omitempty" jsonschema:"exercise (default), rest (a short break inside a block) or breath (shows breathe in / out)."`
	Names    text            `json:"names"`
	Cues     text            `json:"cues,omitempty" jsonschema:"Coaching text per language."`
	Variants map[string]text `json:"variants,omitempty" jsonschema:"Named variants, e.g. {\"knees\": {\"de\": \"auf den Knien\"}}."`
}

type blockDoc struct {
	Names   text      `json:"names" jsonschema:"One item in the exercise list and one segment of the sun ring."`
	Summary text      `json:"summary,omitempty"`
	Steps   []stepDoc `json:"steps" jsonschema:"At least one step."`
}

type stepDoc struct {
	Exercise key     `json:"exercise" jsonschema:"Key of an exercise in the plan's exercises or in the library."`
	Seconds  seconds `json:"seconds"`
	Variant  string  `json:"variant,omitempty" jsonschema:"Key of one of the exercise's variants."`
	Names    text    `json:"names,omitempty" jsonschema:"Own name for this step, overriding the exercise's name."`
	Cues     text    `json:"cues,omitempty" jsonschema:"Own cue for this step, overriding the exercise's cue."`
}

type planSaved struct {
	Key     string `json:"key"`
	Version int    `json:"version" jsonschema:"The plan's newest version after saving."`
	Changed bool   `json:"changed" jsonschema:"False if the content was the same as the newest version, so nothing was saved."`
	Created bool   `json:"created" jsonschema:"True if the plan was new and saved as version 1."`
}

type exercisesOutput struct {
	Exercises []exerciseDoc `json:"exercises" jsonschema:"The whole exercise library, ordered by key."`
}

type sessionOutput struct {
	Person person         `json:"person"`
	Plan   sessionPlan    `json:"plan"`
	Blocks []sessionBlock `json:"blocks"`
	Stats  statsOutput    `json:"stats"`
}

type sessionPlan struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Version      int    `json:"version"`
	VersionID    int64  `json:"versionId" jsonschema:"Global ID of this plan version; log_round takes it."`
	TotalSeconds int    `json:"totalSeconds" jsonschema:"Sum of all steps, without the optional rests the page adds between blocks."`
}

type sessionBlock struct {
	Name    string        `json:"name"`
	Summary string        `json:"summary"`
	Seconds int           `json:"seconds"`
	Steps   []sessionStep `json:"steps"`
}

type sessionStep struct {
	Kind    kind   `json:"kind"`
	Name    string `json:"name"`
	Cue     string `json:"cue" jsonschema:"Coaching text shown during the step; may be empty."`
	Seconds int    `json:"seconds"`
}

type statsOutput struct {
	Streak    int  `json:"streak" jsonschema:"Days in a row with a completed round, counting back from the day (or from the day before if the day has none yet)."`
	TotalDays int  `json:"totalDays" jsonschema:"Days with at least one completed round."`
	DoneToday bool `json:"doneToday" jsonschema:"True if the day has a completed round."`
}
