package inspect

import (
	"errors"
	"testing"
)

func TestReviewMemoryGuardrails(t *testing.T) {
	s := &Session{}
	for _, tc := range [][2]int{{-1, 0}, {5, 0}, {7, -1}, {30, 1}, {0, 30012}} {
		if _, err := s.ReviewMemory(nil, tc[0], tc[1]); err == nil || errors.Is(err, errRead) {
			t.Fatalf("accepted filters %v", tc)
		}
	}
	for _, v := range []*View{{owner: &Session{}, path: "a.ts"}, {owner: s, path: "../private"}} {
		if _, err := s.ReviewMemory(v, 0, 0); !errors.Is(err, errScope) {
			t.Fatal(err)
		}
	}
}

func TestRequestIsOnlyAProposedReplacement(t *testing.T) {
	earlier := MemoryEvidence{MemoryID: "a", Origin: "suggested", RecordedAt: 1, ValidFrom: 1,
		Subject: "formatting", Predicate: "uses", Object: "black", Quote: "Our formatter is Black."}
	later := MemoryEvidence{MemoryID: "b", Origin: "suggested", RecordedAt: 2, ValidFrom: 2, Requested: true,
		Subject: "formatting", Predicate: "uses", Object: "ruff", Quote: "Replace Black with Ruff for formatting."}
	pair := MemoryPair{Kind: "change", Reason: "check request", Earlier: earlier, Later: later}
	r := MemoryReview{Protocol: 1, Scope: "project", AsOf: 3, ReadOnly: true, LocalOnly: true, Total: 1, Items: []MemoryPair{pair}}
	if !r.valid("project", 0, 0) {
		t.Fatal("valid request was rejected")
	}
	for _, change := range []func(*MemoryPair){
		func(p *MemoryPair) { p.Kind = "duplicate" },
		func(p *MemoryPair) { p.Earlier.Requested = true },
		func(p *MemoryPair) { p.Later.Origin, p.Later.FactID = "manual", "id" },
		func(p *MemoryPair) { p.Later.Subject = "linting" },
		func(p *MemoryPair) { p.Earlier.Predicate = "is" },
		func(p *MemoryPair) { p.Later.Object = p.Earlier.Object },
	} {
		r.Items[0] = pair
		change(&r.Items[0])
		if r.valid("project", 0, 0) {
			t.Fatalf("invalid request accepted %+v", r)
		}
	}
}

func TestReviewResponseIsBoundedScopedAndReadOnly(t *testing.T) {
	earlier := MemoryEvidence{MemoryID: "x", Origin: "note", RecordedAt: 2, ValidFrom: 2, Quote: "test"}
	later := earlier
	later.MemoryID = "y"
	pair := MemoryPair{Kind: "duplicate", Reason: "check", Earlier: earlier, Later: later}
	original := MemoryReview{Protocol: 1, Scope: "project", AsOf: 3, ReadOnly: true, LocalOnly: true, Total: 1, Items: []MemoryPair{pair}}
	if !original.valid("project", 0, 0) {
		t.Fatal("valid review was rejected")
	}
	for _, change := range []func(*MemoryReview){
		func(r *MemoryReview) { r.Items[0].Kind = "apply" },
		func(r *MemoryReview) { r.Items[0].Earlier.Origin = "raw" },
		func(r *MemoryReview) { r.Items[0].Earlier.Quote = "" },
		func(r *MemoryReview) { r.Items[0].Later.RecordedAt = 4 },
		func(r *MemoryReview) { r.Protocol = 2 }, func(r *MemoryReview) { r.Scope = "other" },
		func(r *MemoryReview) { r.LocalOnly = false }, func(r *MemoryReview) { r.SourceVerified = true },
		func(r *MemoryReview) { r.ReadOnly = false }, func(r *MemoryReview) { r.Offset = 1 },
		func(r *MemoryReview) { r.Total = 2 }, func(r *MemoryReview) { r.More = true },
	} {
		r := original
		r.Items = []MemoryPair{pair}
		change(&r)
		if r.valid("project", 0, 0) {
			t.Fatalf("invalid review accepted %+v", r)
		}
	}
}
