package selector

import (
	"testing"
	"time"

	"magpie-council/internal/magpie"
)

func TestParseStancesAndApply(t *testing.T) {
	parsed, err := ParseStances("for, against, neutral")
	if err != nil {
		t.Fatalf("ParseStances: %v", err)
	}
	if len(parsed) != 3 || parsed[0] != StanceFor || parsed[1] != StanceAgainst || parsed[2] != StanceNeutral {
		t.Fatalf("parsed = %v", parsed)
	}
	if _, err := ParseStances("for,bogus"); err == nil {
		t.Fatal("expected error for invalid stance")
	}

	models := []magpie.Model{
		{ID: "p/m1", OwnedBy: "p"},
		{ID: "p/m2", OwnedBy: "p"},
		{ID: "p/m3", OwnedBy: "p"},
	}

	// Devil's advocate forces the final seat to "against".
	sel, err := Select(models, nil, Options{
		Provider:      "p",
		Mode:          ModeFast,
		Seats:         3,
		DevilAdvocate: true,
		Now:           time.Now(),
	})
	if err != nil {
		t.Fatalf("Select devil_advocate: %v", err)
	}
	if sel.Seats[0].Stance != "" || sel.Seats[1].Stance != "" || sel.Seats[2].Stance != StanceAgainst {
		t.Fatalf("unexpected devil_advocate stances: %+v", sel.Seats)
	}

	// Explicit stances assign positionally.
	sel2, err := Select(models, nil, Options{
		Provider: "p",
		Mode:     ModeFast,
		Seats:    3,
		Stances:  []string{"pro", "con", "balanced"},
		Now:      time.Now(),
	})
	if err != nil {
		t.Fatalf("Select explicit stances: %v", err)
	}
	if sel2.Seats[0].Stance != StanceFor || sel2.Seats[1].Stance != StanceAgainst || sel2.Seats[2].Stance != StanceNeutral {
		t.Fatalf("unexpected explicit stances: %+v", sel2.Seats)
	}
}
