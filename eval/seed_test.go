package main

import (
	"slices"
	"testing"
	"time"

	"github.com/basecamp/banyan/internal/queue"
)

// clashingStack opens on a candidate of #1, #2 and #3 that git built, though the replay's pairs
// say #1 and #3 clash: #2 undoes what of #1's change #3 cannot merge with. The candidate ends
// with no verdict, so the planner merges the three again once its recheck is due.
func clashingStack(t *testing.T) *Sim {
	t.Helper()
	one, two, three := replayPR(1), replayPR(2), replayPR(3)
	stack := queue.Build{SHA: "x", Base: "t", Pushed: replayStart, Started: replayStart, Chain: []queue.Member{
		{Number: 1, Head: one.Head, Merge: "m1"}, {Number: 2, Head: two.Head, Merge: "m2"}, {Number: 3, Head: three.Head, Merge: "x"},
	}}
	opening, errored := replayTick(4, one, two, three), replayTick(8, one, two, three)
	opening.World.Builds = []queue.Build{stack}
	stack.Verdict = queue.Error
	errored.World.Builds = []queue.Build{stack}
	recs := []queue.Recording{opening, errored, replayTick(40, one, two, three)}
	for i := range recs {
		recs[i].Config = dials(1, 3, false)
	}
	_, w, _ := recordedWindow(t, recs, replayStart.Add(5*time.Minute), replayStart.Add(40*time.Minute))
	shape := replayShape(w)
	shape.Clashing = map[queue.SHA]map[queue.SHA]bool{three.Head: {one.Head: true}, one.Head: {three.Head: true}}
	return NewSim(shape, w.cfg, 1)
}

func TestReplayMergesAgainAStackGitBuiltThoughItsPairsClash(t *testing.T) {
	s := clashingStack(t)
	var rebuilt []queue.Build
	plan := s.plan
	s.plan = func(world queue.World, c queue.Config) []queue.Action {
		acts := plan(world, c)
		for _, a := range acts {
			if a.Do == "push" && a.Build.Kind == queue.Candidate && len(a.Build.Chain) == 3 {
				rebuilt = append(rebuilt, a.Build)
			}
		}
		return acts
	}
	s.Run()
	if len(s.Broken) > 0 {
		t.Fatalf("broken %v", s.Broken)
	}
	if len(rebuilt) == 0 {
		t.Fatalf("the planner never merged the errored stack again")
	}
	for _, b := range rebuilt {
		if b.SHA == "" || b.Chain[2].Merge == "" {
			t.Errorf("the stack was merged again as %q with #3's merge %q, want a commit", b.SHA, b.Chain[2].Merge)
		}
	}
}

// clashingStacks opens on two candidates git built, of #1 and #2 and of #1, #2 and #3, though the
// replay's pairs say #1 and #3 clash. The lower one errors first, so its retry is a commit the
// replay makes, and the upper one errors once that retry stands.
func clashingStacks(t *testing.T) *Sim {
	t.Helper()
	one, two, three := replayPR(1), replayPR(2), replayPR(3)
	lower := queue.Build{SHA: "m2", Base: "t", Pushed: replayStart, Started: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "m1"}, {Number: 2, Head: two.Head, Merge: "m2"}}}
	upper := queue.Build{SHA: "x", Base: "t", Pushed: replayStart, Started: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "m1"}, {Number: 2, Head: two.Head, Merge: "m2"}, {Number: 3, Head: three.Head, Merge: "x"}}}
	opening, lowerErrored, bothErrored := replayTick(1, one, two, three), replayTick(9, one, two, three), replayTick(15, one, two, three)
	opening.World.Builds = []queue.Build{lower, upper}
	lower.Verdict = queue.Error
	lowerErrored.World.Builds = []queue.Build{lower, upper}
	upper.Verdict = queue.Error
	bothErrored.World.Builds = []queue.Build{lower, upper}
	recs := []queue.Recording{opening, lowerErrored, bothErrored, replayTick(60, one, two, three)}
	for i := range recs {
		recs[i].Config = dials(1, 3, false)
	}
	_, w, _ := recordedWindow(t, recs, replayStart.Add(90*time.Second), replayStart.Add(60*time.Minute))
	shape := replayShape(w)
	shape.Clashing = map[queue.SHA]map[queue.SHA]bool{three.Head: {one.Head: true}, one.Head: {three.Head: true}}
	return NewSim(shape, w.cfg, 1)
}

func TestReplayMergesAHeadAStandingChainMergedAboveAnotherOntoARetryTheReplayMade(t *testing.T) {
	s := clashingStacks(t)
	var empty int
	plan := s.plan
	s.plan = func(world queue.World, c queue.Config) []queue.Action {
		acts := plan(world, c)
		for _, a := range acts {
			if a.Do == "push" && a.Build.SHA == "" {
				empty++
			}
		}
		return acts
	}
	s.Run()
	if len(s.Broken) > 0 || empty > 0 {
		t.Fatalf("broken %v, %d builds pushed with no commit", s.Broken, empty)
	}
	for n := 1; n <= 3; n++ {
		if !s.prs[n].landed {
			t.Errorf("#%d did not land", n)
		}
	}
}

func TestReplayRefusesAPairItsPairsClashThatNoStandingChainMergedInThatOrder(t *testing.T) {
	s := clashingStack(t)
	s.play()
	if !merges(s, "m1", 3) {
		t.Error("#3 refused onto #1, which a standing chain merged it above")
	}
	if merges(s, onto(t, s, "t", 3), 1) {
		t.Error("#1 merged onto #3, which no standing chain merged it above")
	}
}

// misseededDay opens on a build whose commits the seeded world cannot hold as the record gives
// them.
func misseededDay(t *testing.T, standing ...queue.Build) *Sim {
	t.Helper()
	w := misseededWindow(t, standing...)
	s := NewSim(replayShape(w), w.cfg, 1)
	s.play()
	return s
}

func misseededWindow(t *testing.T, standing ...queue.Build) window {
	t.Helper()
	one, two := replayPR(1), replayPR(2)
	opening := replayTick(4, one, two)
	opening.World.Builds = standing
	_, w, _ := recordedWindow(t, []queue.Recording{opening, replayTick(40, one, two)}, replayStart.Add(5*time.Minute), replayStart.Add(40*time.Minute))
	return w
}

func TestReplayJudgesNoDayWhoseSeededWorldMisreadsAStandingBuild(t *testing.T) {
	one, two := replayPR(1), replayPR(2)
	for _, tc := range []struct {
		name  string
		build queue.Build
		want  string
	}{
		{"a probe whose members name one merge twice", queue.Build{SHA: "p", Kind: queue.Probe, Round: 1, Of: "c", Base: "t", Pushed: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "a"}, {Number: 2, Head: two.Head, Merge: "a"}}},
			"seed: p reads on t with 1 members, the record's on t with 2"},
		{"a chain whose member merges onto a commit it does not stand on", queue.Build{SHA: "y", Base: "t", Pushed: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "t"}, {Number: 2, Head: two.Head, Merge: "y"}}},
			"seed: y reads on t with 1 members, the record's on t with 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if s := misseededDay(t, tc.build); !slices.Contains(s.Broken, tc.want) {
				t.Errorf("broken %q, want %q", s.Broken, tc.want)
			}
		})
	}
	for _, whole := range []queue.Build{
		{SHA: "z", Base: "t", Pushed: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "m1"}, {Number: 2, Head: two.Head, Merge: "z"}}},
		{SHA: "p", Kind: queue.Probe, Round: 1, Of: "gone", Base: "t", Pushed: replayStart, Chain: []queue.Member{{Number: 2, Head: two.Head, Merge: "m2"}}},
	} {
		if s := misseededDay(t, whole); len(s.Broken) > 0 {
			t.Errorf("broken %q on %s, which the seeded world holds whole", s.Broken, whole.SHA)
		}
	}
}

// A candidate recorded with no members, whose commit another standing chain names as a member's
// merge, is a record git cannot have made. The seeded world says so and plans nothing on it.
func TestReplayPlansNothingOnAnOpeningItMisreads(t *testing.T) {
	one, two := replayPR(1), replayPR(2)
	bare := queue.Build{SHA: "a", Base: "t", Pushed: replayStart}
	stack := queue.Build{SHA: "b", Base: "t", Pushed: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "a"}, {Number: 2, Head: two.Head, Merge: "b"}}}
	w := misseededWindow(t, bare, stack)
	s, planned := NewSim(replayShape(w), w.cfg, 1), 0
	plan := s.plan
	s.plan = func(world queue.World, c queue.Config) []queue.Action {
		planned++
		return plan(world, c)
	}
	s.Run()
	if want := "seed: a reads on t with 1 members, the record's on t with 0"; !slices.Contains(s.Broken, want) || planned > 0 {
		t.Errorf("broken %q after %d plans, want %q and no plan", s.Broken, planned, want)
	}
	_, row := w.simulate(Shape{}, Score{})
	if row.simulatedMeasures == nil || row.InvariantFailures == 0 || row.OpeningPlan != nil || row.NextPlan != nil {
		t.Errorf("the row of a misread opening: %+v, want its failures counted and no plan compared", row.simulatedMeasures)
	}
}

// retriedStanding opens on a retried candidate of #1 and #2: git marked the plain merge of #2 as a
// new try, so the build's own commit is not its last member's merge. It ends errored, so the
// planner works on it again.
func retriedStanding(t *testing.T) *Sim {
	t.Helper()
	one, two := replayPR(1), replayPR(2)
	retried := queue.Build{SHA: "x2", Base: "t", Pushed: replayStart, Started: replayStart, Chain: []queue.Member{{Number: 1, Head: one.Head, Merge: "m1"}, {Number: 2, Head: two.Head, Merge: "x"}}}
	opening, errored := replayTick(4, one, two), replayTick(8, one, two)
	opening.World.Builds = []queue.Build{retried}
	retried.Verdict = queue.Error
	errored.World.Builds = []queue.Build{retried}
	recs := []queue.Recording{opening, errored, replayTick(40, one, two)}
	for i := range recs {
		recs[i].Config = dials(1, 2, false)
	}
	_, w, _ := recordedWindow(t, recs, replayStart.Add(5*time.Minute), replayStart.Add(40*time.Minute))
	return NewSim(replayShape(w), w.cfg, 1)
}

func TestReplayJudgesADayThatOpensOnAStandingRetriedCandidate(t *testing.T) {
	s := retriedStanding(t)
	var pushed []queue.Build
	plan := s.plan
	s.plan = func(world queue.World, c queue.Config) []queue.Action {
		acts := plan(world, c)
		for _, a := range acts {
			if a.Do == "push" {
				pushed = append(pushed, a.Build)
			}
		}
		return acts
	}
	s.Run()
	if len(s.Broken) > 0 {
		t.Fatalf("broken %q", s.Broken)
	}
	for _, b := range pushed {
		if b.SHA == "" {
			t.Errorf("a build of %d members pushed with no commit", len(b.Chain))
		}
	}
	if !s.prs[1].landed || !s.prs[2].landed {
		t.Errorf("#1 landed %v, #2 landed %v", s.prs[1].landed, s.prs[2].landed)
	}
}
