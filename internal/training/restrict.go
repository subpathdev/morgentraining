package training

import (
	"context"
	"fmt"
)

type personKeyContext struct{}

// WithPerson returns a context that says which person is signed in. A transport
// sets it after it has checked who calls.
func WithPerson(ctx context.Context, personKey string) context.Context {
	return context.WithValue(ctx, personKeyContext{}, personKey)
}

// SignedInPerson returns the key of the signed-in person, if there is one.
func SignedInPerson(ctx context.Context) (string, bool) {
	k, ok := ctx.Value(personKeyContext{}).(string)
	return k, ok && k != ""
}

// UseCases are the use cases the transports offer. *Service implements them.
type UseCases interface {
	Today() Date
	People(ctx context.Context) ([]Person, error)
	Roster(ctx context.Context, day Date) ([]PersonPlan, error)
	SavePerson(ctx context.Context, p PersonImport) (created bool, err error)
	Session(ctx context.Context, personKey string, day Date) (Session, error)
	RecordRound(ctx context.Context, personKey string, in RoundInput) (Stats, error)
	Stats(ctx context.Context, personKey string, day Date) (Stats, error)
	Plans(ctx context.Context) ([]PlanVersion, error)
	Plan(ctx context.Context, key string) (PlanVersion, error)
	ImportPlan(ctx context.Context, imp PlanImport) (PlanResult, error)
	Exercises(ctx context.Context) ([]Exercise, error)
}

var _ UseCases = (*Service)(nil)

// Restrict limits the use cases to the signed-in person of the context: they see
// and change only themselves. Plans and exercises are shared, so every
// signed-in person may read and change them. A call without a signed-in person
// is refused.
func Restrict(all UseCases) UseCases { return restricted{all: all} }

type restricted struct{ all UseCases }

func (r restricted) self(ctx context.Context) (string, error) {
	k, ok := SignedInPerson(ctx)
	if !ok {
		return "", fmt.Errorf("this account has no person in Morgentraining yet: sign in once on the page: %w", ErrForbidden)
	}
	return k, nil
}

func (r restricted) own(ctx context.Context, personKey string) error {
	k, err := r.self(ctx)
	if err == nil && k != personKey {
		err = fmt.Errorf("you can only see and change your own person, %q: %w", k, ErrForbidden)
	}
	return err
}

func (r restricted) Today() Date { return r.all.Today() }

func (r restricted) People(ctx context.Context) ([]Person, error) {
	k, err := r.self(ctx)
	if err != nil {
		return nil, err
	}
	people, err := r.all.People(ctx)
	if err != nil {
		return nil, err
	}
	out := []Person{}
	for _, p := range people {
		if p.Key == k {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r restricted) Roster(ctx context.Context, day Date) ([]PersonPlan, error) {
	k, err := r.self(ctx)
	if err != nil {
		return nil, err
	}
	roster, err := r.all.Roster(ctx, day)
	if err != nil {
		return nil, err
	}
	out := []PersonPlan{}
	for _, p := range roster {
		if p.Person.Key == k {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r restricted) SavePerson(ctx context.Context, p PersonImport) (bool, error) {
	if err := r.own(ctx, p.Person.Key); err != nil {
		return false, err
	}
	return r.all.SavePerson(ctx, p)
}

func (r restricted) Session(ctx context.Context, personKey string, day Date) (Session, error) {
	if err := r.own(ctx, personKey); err != nil {
		return Session{}, err
	}
	return r.all.Session(ctx, personKey, day)
}

func (r restricted) RecordRound(ctx context.Context, personKey string, in RoundInput) (Stats, error) {
	if err := r.own(ctx, personKey); err != nil {
		return Stats{}, err
	}
	return r.all.RecordRound(ctx, personKey, in)
}

func (r restricted) Stats(ctx context.Context, personKey string, day Date) (Stats, error) {
	if err := r.own(ctx, personKey); err != nil {
		return Stats{}, err
	}
	return r.all.Stats(ctx, personKey, day)
}

func (r restricted) Plans(ctx context.Context) ([]PlanVersion, error) {
	if _, err := r.self(ctx); err != nil {
		return nil, err
	}
	return r.all.Plans(ctx)
}

func (r restricted) Plan(ctx context.Context, key string) (PlanVersion, error) {
	if _, err := r.self(ctx); err != nil {
		return PlanVersion{}, err
	}
	return r.all.Plan(ctx, key)
}

func (r restricted) ImportPlan(ctx context.Context, imp PlanImport) (PlanResult, error) {
	if _, err := r.self(ctx); err != nil {
		return PlanResult{}, err
	}
	return r.all.ImportPlan(ctx, imp)
}

func (r restricted) Exercises(ctx context.Context) ([]Exercise, error) {
	if _, err := r.self(ctx); err != nil {
		return nil, err
	}
	return r.all.Exercises(ctx)
}
