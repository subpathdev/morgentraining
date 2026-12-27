package training_test

import (
	"context"
	"errors"
	"testing"

	"github.com/subpathdev/morgentraining/internal/training"
)

func TestRestrict(t *testing.T) {
	svc, _ := newService(t, "2026-11-22")
	ctx := context.Background()
	for _, key := range []string{"jan", "mariana"} {
		if _, err := svc.SavePerson(ctx, training.PersonImport{Person: training.Person{Key: key, Name: key, Language: "de"}}); err != nil {
			t.Fatal(err)
		}
	}
	only := training.Restrict(svc)
	day := svc.Today()
	calls := map[string]func(context.Context, string) error{
		"session": func(c context.Context, k string) error { _, err := only.Session(c, k, day); return err },
		"stats":   func(c context.Context, k string) error { _, err := only.Stats(c, k, day); return err },
		"round": func(c context.Context, k string) error {
			_, err := only.RecordRound(c, k, training.RoundInput{})
			return err
		},
		"save": func(c context.Context, k string) error {
			_, err := only.SavePerson(c, training.PersonImport{Person: training.Person{Key: k, Name: "n", Language: "de"}})
			return err
		},
	}
	jan := training.WithPerson(ctx, "jan")
	for name, call := range calls {
		if err := call(jan, "mariana"); !errors.Is(err, training.ErrForbidden) {
			t.Errorf("%s of another person: %v", name, err)
		}
		if err := call(jan, "new-person"); !errors.Is(err, training.ErrForbidden) {
			t.Errorf("%s of a new person: %v", name, err)
		}
		if err := call(jan, "jan"); errors.Is(err, training.ErrForbidden) {
			t.Errorf("%s of oneself: %v", name, err)
		}
		if err := call(ctx, "jan"); !errors.Is(err, training.ErrForbidden) {
			t.Errorf("%s without a signed-in person: %v", name, err)
		}
	}
	if people, err := only.People(jan); err != nil || len(people) != 1 || people[0].Key != "jan" {
		t.Errorf("people: %+v %v", people, err)
	}
	if roster, err := only.Roster(jan, day); err != nil || len(roster) != 1 || roster[0].Person.Key != "jan" {
		t.Errorf("roster: %+v %v", roster, err)
	}
	if _, err := only.Plans(ctx); !errors.Is(err, training.ErrForbidden) {
		t.Errorf("plans without a signed-in person: %v", err)
	}
}

func TestSignIn(t *testing.T) {
	svc, _ := newService(t, "2026-11-22")
	ctx := context.Background()
	first, _ := training.ParseAccount("sub-1")
	second, _ := training.ParseAccount("sub-2")
	p, err := svc.SignIn(ctx, first, "Jan")
	if err != nil || p.Name != "Jan" || !training.ValidKey(p.Key) {
		t.Fatalf("new account: %+v %v", p, err)
	}
	if again, err := svc.SignIn(ctx, first, "Renamed"); err != nil || again != p {
		t.Fatalf("same account: %+v %v", again, err)
	}
	if other, err := svc.SignIn(ctx, second, ""); err != nil || other.Key == p.Key || other.Name != other.Key {
		t.Fatalf("second account without a name: %+v %v", other, err)
	}
	if err := svc.Link(ctx, p.Key, second); !errors.Is(err, training.ErrInvalid) {
		t.Fatalf("reassigning: %v", err)
	}
	for _, bad := range []string{"", "a b", "a\n"} {
		if _, err := training.ParseAccount(bad); err == nil {
			t.Errorf("account %q accepted", bad)
		}
	}
}
