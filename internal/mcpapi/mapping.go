package mcpapi

import (
	"fmt"
	"maps"
	"time"

	"github.com/subpathdev/morgentraining/internal/training"
)

// Mapping between the training domain and the wire types in wire.go.
// Domain types never leave this package as JSON.

// day returns the date, or today if it is empty.
func (d date) day(today training.Date) (training.Date, error) {
	if d == "" {
		return today, nil
	}
	day, err := training.ParseDate(string(d))
	if err != nil {
		return training.Date{}, invalidInput(fmt.Sprintf("date %q: use YYYY-MM-DD", string(d)))
	}
	return day, nil
}

func toPerson(p training.Person, planKey string) person {
	return person{Key: p.Key, Name: p.Name, Language: p.Language, Plan: planKey}
}

func toStats(st training.Stats) statsOutput {
	return statsOutput{Streak: st.Streak, TotalDays: st.TotalDays, DoneToday: st.DoneToday}
}

func toSession(s training.Session) sessionOutput {
	out := sessionOutput{
		Person: toPerson(s.Person, s.Plan.Key),
		Plan: sessionPlan{
			Key:          s.Plan.Key,
			Name:         s.Plan.Name,
			Version:      s.Plan.Version,
			VersionID:    s.Plan.VersionID,
			TotalSeconds: s.Plan.TotalSeconds,
		},
		Stats:  toStats(s.Stats),
		Blocks: make([]sessionBlock, len(s.Blocks)),
	}
	for i, b := range s.Blocks {
		steps := make([]sessionStep, len(b.Steps))
		for j, st := range b.Steps {
			steps[j] = sessionStep{Kind: kind(st.Kind), Name: st.Name, Cue: st.Cue, Seconds: st.Seconds}
		}
		out.Blocks[i] = sessionBlock{Name: b.Name, Summary: b.Summary, Seconds: b.Seconds, Steps: steps}
	}
	return out
}

func (in personInput) toDomain() training.PersonImport {
	return training.PersonImport{
		Person: training.Person{Key: string(in.Key), Name: in.Name, Language: string(in.Language)},
		Plan:   string(in.Plan),
	}
}

func (in roundInput) toDomain() (training.RoundInput, error) {
	day, err := training.ParseDate(string(in.Date))
	if err != nil {
		return training.RoundInput{}, invalidInput(fmt.Sprintf("date %q: use YYYY-MM-DD", string(in.Date)))
	}
	out := training.RoundInput{PlanVersionID: in.PlanVersionID, Date: day, Completed: in.Completed, SkippedSteps: in.SkippedSteps}
	if in.StartedAt != "" {
		if out.StartedAt, err = time.Parse(time.RFC3339, in.StartedAt); err != nil {
			return training.RoundInput{}, invalidInput(fmt.Sprintf("startedAt %q: use RFC 3339, e.g. 2026-11-30T06:45:00+01:00", in.StartedAt))
		}
	}
	return out, nil
}

func toPlanSummary(pv training.PlanVersion) planSummary {
	return planSummary{Key: pv.PlanKey, Names: toText(pv.Names), Version: pv.Version, TotalSeconds: pv.TotalSeconds()}
}

// toPlanOutput returns the version in the form it is edited in: the update_plan
// input, with the exercises it uses in the order the steps first use them.
func toPlanOutput(pv training.PlanVersion) planOutput {
	doc := planDoc{Names: toText(pv.Names), Blocks: make([]blockDoc, len(pv.Blocks))}
	seen := map[string]bool{}
	for i, b := range pv.Blocks {
		block := blockDoc{Names: toText(b.Names), Summary: optText(b.Summaries), Steps: make([]stepDoc, len(b.Steps))}
		for j, s := range b.Steps {
			block.Steps[j] = stepDoc{Exercise: key(s.Exercise), Seconds: seconds(s.Seconds), Variant: s.Variant, Names: optText(s.Names), Cues: optText(s.Cues)}
			if ex, ok := pv.Exercises[s.Exercise]; ok && !seen[s.Exercise] {
				seen[s.Exercise] = true
				doc.Exercises = append(doc.Exercises, toExerciseDoc(ex))
			}
		}
		doc.Blocks[i] = block
	}
	return planOutput{Key: pv.PlanKey, Version: pv.Version, TotalSeconds: pv.TotalSeconds(), Plan: doc}
}

func toExerciseDoc(e training.Exercise) exerciseDoc {
	out := exerciseDoc{Key: key(e.Key), Kind: kind(e.Kind), Names: toText(e.Names), Cues: optText(e.Cues)}
	if len(e.Variants) > 0 {
		out.Variants = make(map[string]text, len(e.Variants))
		for k, v := range e.Variants {
			out.Variants[k] = toText(v)
		}
	}
	return out
}

func (in planUpdateInput) toDomain() training.PlanImport {
	doc := in.Plan
	imp := training.PlanImport{Plan: training.PlanSpec{
		Key: string(in.Key), Names: fromText(doc.Names), CreatedBy: doc.CreatedBy,
		Blocks: make([]training.BlockSpec, len(doc.Blocks)),
	}}
	for _, e := range doc.Exercises {
		ex := training.Exercise{Key: string(e.Key), Kind: training.KindExercise, Names: fromText(e.Names), Cues: fromText(e.Cues)}
		if e.Kind != "" {
			ex.Kind = training.StepKind(e.Kind)
		}
		if len(e.Variants) > 0 {
			ex.Variants = make(map[string]training.Text, len(e.Variants))
			for k, v := range e.Variants {
				ex.Variants[k] = fromText(v)
			}
		}
		imp.Exercises = append(imp.Exercises, ex)
	}
	for i, b := range doc.Blocks {
		block := training.BlockSpec{Names: fromText(b.Names), Summaries: fromText(b.Summary), Steps: make([]training.StepSpec, len(b.Steps))}
		for j, s := range b.Steps {
			block.Steps[j] = training.StepSpec{Exercise: string(s.Exercise), Seconds: int(s.Seconds), Variant: s.Variant, Names: fromText(s.Names), Cues: fromText(s.Cues)}
		}
		imp.Plan.Blocks[i] = block
	}
	return imp
}

func toText(t training.Text) text {
	if t == nil {
		return text{}
	}
	return text(maps.Clone(t))
}

// optText leaves out an empty text, so a client sees only what the author wrote.
func optText(t training.Text) text {
	if len(t) == 0 {
		return nil
	}
	return toText(t)
}

// fromText keeps an absent text absent (nil), as the REST API does, so the
// plan's content hash doesn't depend on the transport.
func fromText(t text) training.Text {
	if t == nil {
		return nil
	}
	return training.Text(maps.Clone(t))
}
