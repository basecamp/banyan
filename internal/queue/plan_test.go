package queue

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type commits struct{}

func (commits) Merge(parent SHA, pr PR, note string) (SHA, bool) {
	return fmt.Sprintf("merge(%s,%d,%q)", parent, pr.Number, note), true
}
func (commits) Mark(parent SHA, note string) SHA { return fmt.Sprintf("mark(%s,%q)", parent, note) }
func (commits) Seen(SHA) bool                    { return false }

// #1 and #2 failed together. The second round's build of #1 alone passed, and its build of the
// trunk has yet to report. The third round has reported whole: both failed again, and so did
// #1 alone, which had just passed. Read in order, that last failure means nothing the rounds
// said holds, so #2 is not blamed on the three builds that would otherwise be its fair test.
func TestNobodyIsBlamedOnARoundReadBeforeTheOneBeforeItIsWhole(t *testing.T) {
	now := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	both := []Member{{1, "h1", "m1"}, {2, "h2", "m2"}}
	build := func(sha SHA, chain []Member, round int, verdict Verdict) Build {
		b := Build{SHA: sha, Kind: Check, Base: "trunk", Chain: chain, Round: round, Of: "m2", Verdict: verdict, Pushed: now, Started: now}
		if round == 0 {
			b.Kind, b.Of = Candidate, ""
		}
		return b
	}
	w := World{Now: now.Add(time.Hour), Trunk: "trunk", Repo: commits{},
		PRs: []PR{{Number: 1, Head: "h1", Queued: now, Checks: Success}, {Number: 2, Head: "h2", Queued: now, Checks: Success}},
		Builds: []Build{
			build("m2", both, 0, Failure),
			build("both1", both, 1, Failure), build("one1", both[:1], 1, Failure),
			build("one2", both[:1], 2, Success), build("trunk2", nil, 2, Pending),
			build("both3", both, 3, Failure), build("one3", both[:1], 3, Failure),
		}}
	for _, a := range Plan(w, Config{Slots: 3, MaxBatch: 2, Cancels: true, Recheck: 10 * time.Minute}) {
		if a.Do == "eject" {
			t.Errorf("ejected #%d as %s on %v, with the second round still running", a.PR, a.Cause, a.Evidence)
		}
	}

	// Once the trunk's build passes, the rounds are whole, and the third round's failure of #1
	// alone starts them over: still nobody is blamed, and a fourth round begins, though each
	// pull request's three builds are all there in the rounds that no longer hold.
	w.Builds[4].Verdict = Success
	fourth := 0
	for _, a := range Plan(w, Config{Slots: 3, MaxBatch: 2, Cancels: true, Recheck: 10 * time.Minute}) {
		if a.Do == "eject" {
			t.Errorf("ejected #%d as %s on %v, though #1 alone failed after it had passed", a.PR, a.Cause, a.Evidence)
		}
		if a.Do == "push" && a.Build.Round == 4 {
			fourth++
		}
	}
	if fourth != 2 {
		t.Errorf("the rounds started over with %d builds of a fourth round, where both pull requests' tests begin again", fourth)
	}
}

// Three of five queued pull requests are labelled to go first, and the trunk passes. They go
// ahead of the rest, and one candidate holds all five: a batch ends at a pull request labelled
// first only while the trunk is red, when that pull request is its fix.
func TestPullRequestsLabelledFirstBatchWithTheRestWhileTheTrunkPasses(t *testing.T) {
	now := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	w := World{Now: now, Trunk: "trunk", Repo: commits{}}
	for n := 1; n <= 5; n++ {
		w.PRs = append(w.PRs, PR{Number: n, Head: fmt.Sprintf("h%d", n), Queued: now.Add(time.Duration(n) * time.Minute), First: n >= 3, Checks: Success})
	}
	var pushed [][]int
	for _, a := range Plan(w, Config{Slots: 3, MaxBatch: 12, Recheck: 10 * time.Minute}) {
		if a.Do == "push" {
			var ns []int
			for _, m := range a.Build.Chain {
				ns = append(ns, m.Number)
			}
			pushed = append(pushed, ns)
		}
	}
	if want := [][]int{{3, 4, 5, 1, 2}}; fmt.Sprint(pushed) != fmt.Sprint(want) {
		t.Errorf("pushed candidates of %v, want one of %v", pushed, want)
	}
}

func member(n int, merge SHA) Member { return Member{n, fmt.Sprintf("h%d", n), merge} }

func queuedAt(now time.Time, numbers ...int) (prs []PR) {
	for _, n := range numbers {
		prs = append(prs, PR{Number: n, Head: fmt.Sprintf("h%d", n), Queued: now.Add(time.Duration(n) * time.Minute), Checks: Success})
	}
	return prs
}

func ejections(acts []Action) (numbers []int, evidence [][]SHA) {
	for _, a := range acts {
		if a.Do == "eject" {
			numbers, evidence = append(numbers, a.PR), append(evidence, a.Evidence)
		}
	}
	return numbers, evidence
}

// #1 breaks the build and #2 does not. The second round lost its build of #1 alone, which was
// the pass #2's test wanted, and its build of the trunk passed, which was the pass #1's test
// wanted. A round that lost a build still says what its other builds said: #1 failed, the trunk
// then passed, and #1 failed again, so #1 leaves. It used to wait with no end, its test whole
// and the trunk's pass unread.
func TestARoundThatLostABuildStillCountsTheBuildsThatReported(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	both := []Member{member(1, "m1"), member(2, "m2")}
	check := func(sha SHA, chain []Member, round int, verdict Verdict) Build {
		return Build{SHA: sha, Kind: Check, Base: "trunk", Chain: chain, Round: round, Of: "m2", Verdict: verdict, Pushed: now, Started: now}
	}
	w := World{Now: now.Add(time.Hour), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2),
		Builds: []Build{
			{SHA: "m2", Base: "trunk", Chain: both, Verdict: Failure, Pushed: now, Started: now},
			check("both1", both, 1, Failure), check("one1", both[:1], 1, Failure),
			check("one2", both[:1], 2, Error), check("trunk2", nil, 2, Success),
			check("one3", both[:1], 3, Failure),
		}}
	numbers, evidence := ejections(Plan(w, Config{Slots: 2, MaxBatch: 2, Recheck: 10 * time.Minute}))
	if fmt.Sprint(numbers) != "[1]" || fmt.Sprint(evidence) != "[[trunk2 one1 one3]]" {
		t.Errorf("ejected %v on %v, where #1 leaves on the trunk's pass between its two failures", numbers, evidence)
	}
}

// #2 clashes with #1, and #3 with #2. A probe of #1 failed while the trunk was red, so #2 and
// #3 were built without it and failed too. Now both tests are whole: #2 fails on #1, and #3
// fails on #2. Only #2 leaves. #3's test passed on a tree holding #2, which says nothing of the
// queue once #2 is gone, and #3 lands with #1.
func TestNobodyIsBlamedAgainstAPullRequestThatLeavesInTheSameTick(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	three := []Member{member(1, "a1"), member(2, "a2"), member(3, "a3")}
	two := []Member{member(2, "b2"), member(3, "b3")}
	probe := func(sha, of SHA, chain []Member, round int, verdict Verdict) Build {
		return Build{SHA: sha, Kind: Probe, Base: "trunk", Chain: chain, Round: round, Of: of, Verdict: verdict, Pushed: now, Started: now}
	}
	w := World{Now: now.Add(time.Hour), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2, 3),
		Builds: []Build{
			{SHA: "a3", Base: "trunk", Chain: three, Verdict: Failure, Pushed: now, Started: now},
			probe("a-two-1", "a3", three[:2], 1, Failure), probe("a-one-1", "a3", three[:1], 1, Success), probe("a-trunk-1", "a3", nil, 1, Success),
			probe("a-one-2", "a3", three[:1], 2, Success),
			probe("a-two-3", "a3", three[:2], 3, Failure),
			{SHA: "b3", Base: "trunk", Chain: two, Verdict: Failure, Pushed: now, Started: now},
			probe("b-one-1", "b3", two[:1], 1, Success), probe("b-trunk-1", "b3", nil, 1, Success),
			probe("b-two-2", "b3", two, 2, Failure),
			probe("b-one-3", "b3", two[:1], 3, Success),
			probe("b-two-4", "b3", two, 4, Failure),
		}}
	numbers, _ := ejections(Plan(w, Config{Slots: 2, MaxBatch: 3, Probes: true, Recheck: 10 * time.Minute}))
	if fmt.Sprint(numbers) != "[2]" {
		t.Errorf("ejected %v, where only #2 leaves and #3's test against it proves nothing once it is gone", numbers)
	}
}

// #1 and #2 failed together, and #2 breaks the build. #1 was cleared and has landed, so the
// red candidate now stands on the trunk that holds #1, and its builds of #1 alone are builds
// of that trunk. The second round's was one of them, and failed. That round also built the
// old trunk, without #1, and it passed: a build of a tree from below the landing, which is no
// pass between #2's two failures. So #2 is not blamed on it, and the rounds go on.
func TestABuildFromBelowALandingIsNoPartOfARedCandidatesRounds(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	two := []Member{member(2, "m2")}
	check := func(sha, base SHA, chain []Member, round int, verdict Verdict) Build {
		return Build{SHA: sha, Kind: Check, Base: base, Chain: chain, Round: round, Of: "m2", Verdict: verdict, Pushed: now, Started: now}
	}
	w := World{Now: now.Add(time.Hour), Trunk: "m1", Repo: commits{}, PRs: queuedAt(now, 2),
		Builds: []Build{
			{SHA: "m2", Base: "m1", Chain: two, Verdict: Failure, Pushed: now, Started: now},
			check("both1", "m1", two, 1, Failure), check("one1", "m1", nil, 1, Success),
			check("one2", "m1", nil, 2, Failure), check("old2", "old", nil, 2, Success),
			check("both3", "m1", two, 3, Failure), check("one3", "m1", nil, 3, Success),
		}}
	acts := Plan(w, Config{Slots: 2, MaxBatch: 2, Recheck: 10 * time.Minute})
	if numbers, evidence := ejections(acts); len(numbers) > 0 {
		t.Errorf("ejected %v on %v, where the pass between the failures was a build of the old trunk", numbers, evidence)
	}
	fourth := false
	for _, a := range acts {
		fourth = fourth || (a.Do == "push" && a.Build.Round == 4)
	}
	if !fourth {
		t.Errorf("no fourth round began, where #2's test starts again after the trunk's own failure: %+v", acts)
	}
}

// #1 and #2 failed together, and the first round's build of both outlived the timeout before
// CI began it. It may yet begin and fail after the rounds pushed since, and read by its round
// that failure would stand before their pass. So the round pushed past it skips a number, and
// the late failure is in no test: a CI broken for a while after the pass would fail both
// builds of both. Where CI had begun the build, the next round is the next number. Where the
// rounds are in a row, #2 leaves, however long the tick took to push each: on a CI that does
// not say when it begins a build, each round waited for the last to report.
func TestARoundPushedPastABuildCIHadNotBegunSkipsANumberThatNoTestSpans(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	both := []Member{member(1, "m1"), member(2, "m2")}
	check := func(sha SHA, chain []Member, round int, verdict Verdict, pushed int) Build {
		return Build{SHA: sha, Kind: Check, Base: "trunk", Chain: chain, Round: round, Of: "m2", Verdict: verdict, Pushed: at(pushed)}
	}
	cfg := Config{Slots: 2, MaxBatch: 2, Timeout: 90 * time.Minute, Recheck: 10 * time.Minute}
	pushed := func(started time.Time) (rounds []int) {
		slow := check("both1", both, 1, Pending, 0)
		slow.Started = started
		w := World{Now: at(91), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2),
			Builds: []Build{{SHA: "m2", Base: "trunk", Chain: both, Verdict: Failure, Pushed: now}, slow, check("one1", both[:1], 1, Success, 0)}}
		for _, a := range Plan(w, cfg) {
			if a.Do == "push" && a.Build.Of == "m2" {
				rounds = append(rounds, a.Build.Round)
			}
		}
		return rounds
	}
	if rounds := pushed(time.Time{}); len(rounds) == 0 || slices.Max(rounds) != 3 || slices.Min(rounds) != 3 {
		t.Errorf("pushed rounds %v past a build CI had not begun, where the round skips to 3", rounds)
	}
	if rounds := pushed(at(1)); len(rounds) == 0 || slices.Max(rounds) != 2 || slices.Min(rounds) != 2 {
		t.Errorf("pushed rounds %v past a build CI had begun, where the next round is 2", rounds)
	}

	tested := func(pass int) []int {
		w := World{Now: at(300), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2),
			Builds: []Build{
				{SHA: "m2", Base: "trunk", Chain: both, Verdict: Failure, Pushed: now},
				check("both1", both, 1, Failure, 0), check("one1", both[:1], 1, Success, 0),
				check("one", both[:1], pass, Success, 91), check("both", both, pass+1, Failure, 182),
			}}
		numbers, _ := ejections(Plan(w, cfg))
		return numbers
	}
	if numbers := tested(3); len(numbers) > 0 {
		t.Errorf("ejected %v across a skipped round, where the first failure may have begun after the pass", numbers)
	}
	if numbers := tested(2); fmt.Sprint(numbers) != "[2]" {
		t.Errorf("ejected %v, where #2's test is three rounds in a row and it leaves", numbers)
	}
}

// A candidate is building. One more would add #2 and #3 alone, so with gather at three it
// waits for a third, and is built once #4 is ready too. With nothing building it takes what
// is ready, and a pull request labelled to go first is never held back.
func TestACandidateWaitsToGatherWhileAnotherBuilds(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	cfg := Config{Slots: 3, MaxBatch: 8, Gather: 3, Recheck: 10 * time.Minute}
	building := Build{SHA: "m1", Base: "trunk", Chain: []Member{member(1, "m1")}, Verdict: Pending, Pushed: now, Started: now}
	added := func(builds []Build, first int, numbers ...int) (sizes []int) {
		w := World{Now: now.Add(time.Minute), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, numbers...), Builds: builds}
		for i := range w.PRs {
			w.PRs[i].First = w.PRs[i].Number == first
		}
		for _, a := range Plan(w, cfg) {
			if a.Do == "push" {
				sizes = append(sizes, len(a.Build.Chain))
			}
		}
		return sizes
	}
	if sizes := added([]Build{building}, 0, 1, 2, 3); len(sizes) > 0 {
		t.Errorf("pushed candidates of %v, where two pull requests wait for a third while #1 builds", sizes)
	}
	if sizes := added([]Build{building}, 0, 1, 2, 3, 4); fmt.Sprint(sizes) != "[4]" {
		t.Errorf("pushed candidates of %v, where three have gathered and are built on #1", sizes)
	}
	if sizes := added(nil, 0, 2); fmt.Sprint(sizes) != "[1]" {
		t.Errorf("pushed candidates of %v, where nothing is building and #2 is built alone", sizes)
	}
	if sizes := added([]Build{building}, 2, 1, 2); fmt.Sprint(sizes) != "[2]" {
		t.Errorf("pushed candidates of %v, where #2 goes first and is built at once", sizes)
	}
}

// Probes pass on #1's red tree, a whole build of it is late and then fails, and probes pushed
// meanwhile pass on it again in a later round. Once a whole build has failed where probes
// passed, their passing says nothing: the rounds go on to #1's test as whole builds, and it
// leaves, where the queue once built the red tree whole again after every failure.
func TestProbesThatPassAfterAWholeBuildFailedDoNotAskForItAgain(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	one := []Member{member(1, "m1")}
	round := func(sha SHA, kind Kind, chain []Member, n int, verdict Verdict) Build {
		at := now.Add(time.Duration(n) * time.Minute)
		return Build{SHA: sha, Kind: kind, Base: "trunk", Chain: chain, Round: n, Of: "m1", Verdict: verdict, Pushed: at, Started: at}
	}
	builds := []Build{
		{SHA: "m1", Base: "trunk", Chain: one, Verdict: Failure, Pushed: now, Started: now},
		round("p1", Probe, one, 1, Success), round("p2", Probe, nil, 2, Failure),
		round("c4", Check, one, 4, Failure),
		round("p6a", Probe, nil, 6, Success), round("p6b", Probe, one, 6, Success),
		round("c7", Check, one, 7, Failure),
	}
	cfg := Config{Slots: 1, MaxBatch: 1, Probes: true, Recheck: 10 * time.Minute}
	w := World{Now: now.Add(time.Hour), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: builds}
	var pushed []string
	for _, a := range Plan(w, cfg) {
		if a.Do == "push" && a.Build.Of == "m1" {
			pushed = append(pushed, fmt.Sprintf("%d of %d", a.Build.Round, len(a.Build.Chain)))
		}
	}
	if fmt.Sprint(pushed) != "[8 of 0]" {
		t.Errorf("pushed rounds %v, where round 8 builds the trunk alone, the pass of #1's test", pushed)
	}
	w.Builds = append(builds, round("c8", Check, nil, 8, Success), round("c9", Check, one, 9, Failure))
	if numbers, _ := ejections(Plan(w, cfg)); fmt.Sprint(numbers) != "[1]" {
		t.Errorf("ejected %v, where #1 failed, the trunk passed without it and it failed again", numbers)
	}
}

// The trunk broke under #1's candidate: probes of the trunk alone and of #1 on it both failed.
// A round later both pass. The trunk no longer fails, so the queue builds #1's tree whole at
// once and says so, where it once held for the recheck and went on saying the trunk failed.
func TestATrunkThatPassesAgainUnderProbesIsNoLongerHeld(t *testing.T) {
	now := time.Date(2026, 11, 14, 22, 0, 0, 0, time.UTC)
	one := []Member{member(1, "m1")}
	probe := func(sha SHA, chain []Member, n int, verdict Verdict) Build {
		at := now.Add(time.Duration(n) * time.Minute)
		return Build{SHA: sha, Kind: Probe, Base: "trunk", Chain: chain, Round: n, Of: "m1", Verdict: verdict, Pushed: at, Started: at}
	}
	w := World{Now: now.Add(3 * time.Minute), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1),
		Builds: []Build{
			{SHA: "m1", Base: "trunk", Chain: one, Verdict: Failure, Pushed: now, Started: now},
			probe("p1a", nil, 1, Failure), probe("p1b", one, 1, Failure),
			probe("p2a", nil, 2, Success), probe("p2b", one, 2, Success),
		}}
	var pushed, notes []string
	for _, a := range Plan(w, Config{Slots: 1, MaxBatch: 1, Probes: true, Recheck: 10 * time.Minute}) {
		switch a.Do {
		case "push":
			pushed = append(pushed, fmt.Sprintf("kind %d, round %d of %d", a.Build.Kind, a.Build.Round, len(a.Build.Chain)))
		case "note":
			notes = append(notes, a.Text)
		}
	}
	if want := fmt.Sprintf("[kind %d, round 3 of 1]", Check); fmt.Sprint(pushed) != want {
		t.Errorf("pushed %v, want %s: a whole build of #1's tree, as probes passed on it", pushed, want)
	}
	if slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, redTrunk) }) {
		t.Errorf("notes %q say the trunk is failing, where its probe passed", notes)
	}
}

// The trunk fails by itself: #1's candidate failed, and so did the probes of the trunk alone and
// of #1 on it. #3, labelled first as #1 is, was then built alone and failed too. #1 on #3 is a
// tree no build has tried, so it is built next, where #1 once waited on its own red candidate
// and two fixes that pass only together never met. #1 on the trunk is not built again, and #2,
// which nobody labelled as a fix, waits.
func TestAFixARedCandidateHoldsIsStackedOnAnotherWhileTheTrunkFails(t *testing.T) {
	now := time.Date(2026, 11, 14, 23, 0, 0, 0, time.UTC)
	m1, m3 := SHA(`merge(trunk,1,"")`), SHA(`merge(trunk,3,"")`)
	one, three := []Member{member(1, m1)}, []Member{member(3, m3)}
	probe := func(sha SHA, chain []Member) Build {
		at := now.Add(time.Minute)
		return Build{SHA: sha, Kind: Probe, Base: "trunk", Chain: chain, Round: 1, Of: m1, Verdict: Failure, Pushed: at, Started: at}
	}
	prs := queuedAt(now, 1, 2, 3)
	prs[0].First, prs[2].First = true, true
	w := World{Now: now.Add(3 * time.Minute), Trunk: "trunk", Repo: commits{}, PRs: prs,
		Builds: []Build{
			{SHA: m1, Base: "trunk", Chain: one, Verdict: Failure, Pushed: now, Started: now},
			probe("p1a", nil), probe("p1b", one),
			{SHA: m3, Base: "trunk", Chain: three, Verdict: Failure, Pushed: now, Started: now},
		}}
	var pushed [][]int
	for _, a := range Plan(w, Config{Slots: 3, MaxBatch: 8, Probes: true, Recheck: 10 * time.Minute}) {
		if a.Do == "push" {
			var ns []int
			for _, m := range a.Build.Chain {
				ns = append(ns, m.Number)
			}
			pushed = append(pushed, ns)
		}
	}
	if fmt.Sprint(pushed) != "[[3 1]]" {
		t.Errorf("pushed %v, want [[3 1]]: the two fixes together, and nothing else while the trunk fails", pushed)
	}
}

// While the trunk fails, a fix is never built again as the tree its red candidate tested. #1
// alone on the trunk has failed, so nothing is pushed for it. And where #1 and #2 failed
// together and #1 is being built again alone on a new commit, #2 on that commit is the same
// two pull requests in the same order, so it is not built either: a candidate stacked on it
// would read as stacked on the red one.
func TestAFixIsNotBuiltAgainAsTheTreeItsRedCandidateTested(t *testing.T) {
	now := time.Date(2026, 11, 14, 23, 30, 0, 0, time.UTC)
	m1 := SHA(`merge(trunk,1,"")`)
	m12 := SHA(fmt.Sprintf("merge(%s,2,%q)", m1, ""))
	one, both := []Member{member(1, m1)}, []Member{member(1, m1), member(2, m12)}
	held := func(red []Member, extra ...Build) World {
		of := red[len(red)-1].Merge
		builds := []Build{{SHA: of, Base: "trunk", Chain: red, Verdict: Failure, Pushed: now, Started: now}}
		for j := 0; j <= len(red); j++ {
			at := now.Add(time.Minute)
			builds = append(builds, Build{SHA: fmt.Sprintf("p%d", j), Kind: Probe, Base: "trunk", Chain: red[:j], Round: 1, Of: of, Verdict: Failure, Pushed: at, Started: at})
		}
		prs := queuedAt(now, 1, 2)[:len(red)]
		for i := range prs {
			prs[i].First = true
		}
		return World{Now: now.Add(3 * time.Minute), Trunk: "trunk", Repo: commits{}, PRs: prs, Builds: append(builds, extra...)}
	}
	again := Build{SHA: "a2", Base: "trunk", Chain: []Member{member(1, "a2")}, Verdict: Pending, Pushed: now, Started: now}
	for name, w := range map[string]World{"#1 alone": held(one), "#2 on #1 built again": held(both, again)} {
		for _, a := range Plan(w, Config{Slots: 3, MaxBatch: 8, Probes: true, Recheck: 10 * time.Minute}) {
			if a.Do == "push" {
				t.Errorf("%s: pushed %+v, where the trunk fails and that tree has been tried", name, a.Build.Chain)
			}
		}
	}
}

// #1 and #2 pass alone and fail together, and two red candidates hold them in opposite orders,
// each with its test whole: one blames #2 on a tree holding #1, the other #1 on a tree holding
// #2. Each stands on the other, so the first leaves, and the queue does not wait on both with
// no end.
func TestOneLeavesWhereTwoTestsStandOnEachOther(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	ab := []Member{member(1, "a"), member(2, "ab")}
	ba := []Member{member(2, "b"), member(1, "ba")}
	check := func(sha, of SHA, chain []Member, round int, verdict Verdict) Build {
		return Build{SHA: sha, Kind: Check, Base: "trunk", Chain: chain, Round: round, Of: of, Verdict: verdict, Pushed: now, Started: now}
	}
	w := World{Now: now.Add(time.Hour), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2),
		Builds: []Build{
			{SHA: "ab", Base: "trunk", Chain: ab, Verdict: Failure, Pushed: now, Started: now},
			{SHA: "ba", Base: "trunk", Chain: ba, Verdict: Failure, Pushed: now, Started: now},
			check("a1", "ab", ab, 1, Failure), check("a2", "ab", ab[:1], 2, Success), check("a3", "ab", ab, 3, Failure),
			check("b1", "ba", ba, 1, Failure), check("b2", "ba", ba[:1], 2, Success), check("b3", "ba", ba, 3, Failure),
		}}
	if numbers, _ := ejections(Plan(w, Config{Slots: 2, MaxBatch: 2, Recheck: 10 * time.Minute})); len(numbers) != 1 {
		t.Errorf("ejected %v, where exactly one of the two leaves", numbers)
	}
}

func TestAProbeNamesTheContextsThatFailedOnTheRedBuild(t *testing.T) {
	now := time.Date(2026, 11, 14, 21, 0, 0, 0, time.UTC)
	chain := []Member{member(1, "m1"), member(2, "m2")}
	red := Build{SHA: "m2", Base: "trunk", Chain: chain, Verdict: Failure, Failed: []string{"apple (ci)", "linux (ci)"}, Pushed: now, Started: now}
	w := World{Now: now.Add(time.Minute), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2), Builds: []Build{red}}
	probes, whole := 0, 0
	for _, a := range Plan(w, Config{Slots: 2, MaxBatch: 2, Probes: true}) {
		if a.Do == "push" && a.Build.Kind == Probe {
			probes++
			if !strings.Contains(a.Build.SHA, `Banyan-Probe-Of: m2\nBanyan-Probe-Failed: apple (ci)\nBanyan-Probe-Failed: linux (ci)`) {
				t.Errorf("a probe of the red build is marked %s, where it names the two contexts that failed on it", a.Build.SHA)
			}
		}
	}
	for _, a := range Plan(w, Config{Slots: 2, MaxBatch: 2}) {
		if a.Do == "push" && a.Build.Round > 0 {
			whole++
			if strings.Contains(a.Build.SHA, "Banyan-Probe") {
				t.Errorf("a whole build is marked %s, where it runs every job and names none", a.Build.SHA)
			}
		}
	}
	if probes == 0 || whole == 0 {
		t.Errorf("pushed %d probes and %d whole builds of a red candidate, where each plan pushes a round", probes, whole)
	}
}

// #1's candidate failed, and the first round's probe of #1 and the second's of the trunk alone
// are out. Then the candidate reads passed, or pending, on the same commit: no attempt that
// failed is left for a probe to name, so the third round goes out as a whole build.
func TestARoundOfARedWhoseOwnAttemptNoLongerReadsFailedIsAWholeBuild(t *testing.T) {
	now := time.Unix(0, 0)
	one := []Member{member(1, "m1")}
	probe := func(sha SHA, chain []Member, n int) Build {
		at := now.Add(time.Duration(n) * time.Minute)
		return Build{SHA: sha, Kind: Probe, Base: "trunk", Chain: chain, Round: n, Of: "m1", Verdict: Pending, Pushed: at, Started: at}
	}
	for _, verdict := range []Verdict{Success, Pending} {
		w := World{Now: now.Add(10 * time.Minute), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1),
			Builds: []Build{
				{SHA: "m1", Base: "trunk", Chain: one, Verdict: verdict, Pushed: now, Started: now},
				probe("p1", one, 1), probe("p2", nil, 2),
			}}
		var pushed []string
		for _, a := range Plan(w, Config{Slots: 1, MaxBatch: 1, Probes: true, Recheck: 10 * time.Minute}) {
			if a.Do == "push" {
				pushed = append(pushed, a.Build.SHA)
			}
		}
		want := fmt.Sprintf("[mark(m1,%q)]", "Banyan-Try: 1\nBanyan-Round: 3\nBanyan-Of: m1\nBanyan-Check: whole")
		if fmt.Sprint(pushed) != want {
			t.Errorf("with the candidate's verdict %d, pushed %v, want %s", verdict, pushed, want)
		}
	}
}

func TestKeepLandedExpiryUsesOnlyTheMark(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, kind := range []Kind{Candidate, Check, Probe} {
		for _, verdict := range []Verdict{Pending, Success, Failure, Error} {
			for _, tc := range []struct {
				name string
				mark time.Time
				due  bool
			}{
				{"recent", now.Add(-time.Minute), false}, {"boundary", now.Add(-3 * time.Minute), true},
				{"old", now.Add(-time.Hour), true}, {"future", now.Add(time.Minute), false},
			} {
				t.Run(fmt.Sprintf("%d/%d/%s", kind, verdict, tc.name), func(t *testing.T) {
					b := Build{SHA: "landed", Kind: kind, Landed: tc.mark, Verdict: verdict, Pushed: now.Add(-24 * time.Hour)}
					w := World{Now: now, Trunk: "trunk", Repo: commits{}, Builds: []Build{b}}
					acts := Plan(w, Config{Keep: 3 * time.Minute, Timeout: time.Minute})
					var want []Action
					if tc.due {
						want = []Action{{Do: "delete", SHA: b.SHA}}
					}
					if !reflect.DeepEqual(acts, want) {
						t.Fatalf("got %+v, want %+v", acts, want)
					}
				})
			}
		}
	}
}

func TestKeepLandedPendingCandidateKeepsSlotWithoutCancellation(t *testing.T) {
	now := time.Now()
	for _, cancels := range []bool{false, true} {
		t.Run(fmt.Sprint(cancels), func(t *testing.T) {
			w := World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: []Build{{SHA: "landed", Base: "landed", Verdict: Pending, Started: now}}}
			c := Config{Cancels: cancels, Slots: 1, MaxBatch: 1}
			want := Plan(w, c)
			c.Keep = time.Minute
			acts := Plan(w, c)
			if !reflect.DeepEqual(acts, want) {
				t.Fatalf("got %+v, want keep unset %+v", acts, want)
			}
			pushed := slices.ContainsFunc(acts, func(a Action) bool { return a.Do == "push" && a.Build.Kind == Candidate })
			deleted := slices.ContainsFunc(acts, func(a Action) bool { return a.Do == "delete" && a.SHA == "landed" })
			if pushed != cancels || deleted != cancels {
				t.Fatalf("cancels=%v: pushed=%v deleted=%v: %+v", cancels, pushed, deleted, acts)
			}
		})
	}
}

func TestKeepUnmarkedBuildMatchesWithoutKeep(t *testing.T) {
	now := time.Now()
	for _, kind := range []Kind{Candidate, Check, Probe} {
		for _, verdict := range []Verdict{Pending, Success, Failure, Error} {
			for _, cancels := range []bool{false, true} {
				for _, timeout := range []time.Duration{0, time.Minute} {
					t.Run(fmt.Sprintf("%d/%d/%v/%s", kind, verdict, cancels, timeout), func(t *testing.T) {
						b := Build{SHA: "landed", Base: "landed", Kind: kind, Verdict: verdict, Pushed: now.Add(-time.Hour)}
						w := World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: []Build{b}}
						c := Config{Slots: 1, MaxBatch: 1, Cancels: cancels, Timeout: timeout}
						want := Plan(w, c)
						c.Keep = time.Hour
						if got := Plan(w, c); !reflect.DeepEqual(got, want) {
							t.Fatalf("got %+v, want keep unset %+v", got, want)
						}
					})
				}
			}
		}
	}
}

func TestKeepLandedBuildJoinsNoRedGroupOrRound(t *testing.T) {
	now := time.Now()
	chain := []Member{member(1, "m1")}
	for _, round := range []int{0, 1} {
		w := World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: []Build{
			{SHA: "m1", Base: "trunk", Chain: chain, Verdict: Failure},
			{SHA: "round", Kind: Check, Base: "trunk", Chain: chain, Round: 1, Of: "m1", Verdict: Pending, Pushed: now},
		}}
		if round == 0 {
			w.Builds[0].Landed = now
		} else {
			w.Builds[1].Landed = now
			w.Builds[1].Verdict = Success
		}
		c := Config{Keep: time.Minute, Slots: 1, MaxBatch: 1}
		p := &plan{w: w, c: c, open: map[int]PR{}, waits: map[int]string{}}
		p.admit()
		p.read()
		if round == 0 && len(p.reds) != 0 {
			t.Fatalf("landed candidate joined red group: %+v", p.reds)
		}
		for _, r := range p.reds {
			for _, b := range append(r.built, r.builds...) {
				if !b.Landed.IsZero() {
					t.Fatalf("landed build read as round: %+v", b)
				}
			}
		}
		without := w
		without.Builds = slices.DeleteFunc(slices.Clone(w.Builds), func(b Build) bool { return !b.Landed.IsZero() })
		if got, want := Plan(w, c), Plan(without, c); !reflect.DeepEqual(got, want) {
			t.Fatalf("round=%d got %+v, want %+v", round, got, want)
		}
	}
}

func TestKeepLandedBuildIsNeverStackedOnLandedOrPushedAgain(t *testing.T) {
	now := time.Now()
	for _, verdict := range []Verdict{Pending, Success, Failure} {
		w := World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 2), Builds: []Build{{SHA: "landed", Base: "trunk", Chain: []Member{member(1, "m1")}, Landed: now, Verdict: verdict}}}
		c := Config{Keep: time.Minute, Slots: 2, MaxBatch: 1}
		acts := Plan(w, c)
		w.Builds = nil
		if want := Plan(w, c); !reflect.DeepEqual(acts, want) {
			t.Fatalf("verdict=%d got %+v, want %+v", verdict, acts, want)
		}
		for _, a := range acts {
			if a.Do == "land" || a.Do == "push" && strings.Contains(a.Build.SHA, "landed") {
				t.Fatalf("reused landed commit: %+v", acts)
			}
		}
	}
}

func TestKeepVerifyRefusesAnAlreadyLandedCandidate(t *testing.T) {
	w := World{Trunk: "m", Builds: []Build{{SHA: "m", Base: "m", Verdict: Success}}}
	if err := Verify(w, Action{Do: "land", SHA: "m"}); err == nil {
		t.Fatal("already landed candidate was approved")
	}
}

func TestKeepUnlandedDroppedBuildsGoImmediately(t *testing.T) {
	now := time.Now()
	for _, kind := range []Kind{Candidate, Check, Probe} {
		for _, verdict := range []Verdict{Pending, Success, Failure, Error} {
			for _, cancels := range []bool{false, true} {
				b := Build{SHA: "old", Kind: kind, Base: "trunk", Chain: []Member{member(1, "m1")}, Verdict: verdict}
				w := World{Now: now, Trunk: "trunk", Repo: commits{}, Builds: []Build{b}}
				c := Config{Cancels: cancels}
				want := Plan(w, c)
				c.Keep = time.Hour
				got := Plan(w, c)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("kind=%d verdict=%d cancels=%v got %+v want %+v", kind, verdict, cancels, got, want)
				}
				retained := kind == Candidate && verdict == Pending && !cancels
				if !retained && (len(got) != 1 || got[0].Do != "delete") {
					t.Fatalf("unlanded discarded build survived: %+v", got)
				}
			}
		}
	}
}

func TestKeepUnlandedLifecyclesMatchWithoutKeep(t *testing.T) {
	now := time.Now()
	for _, kind := range []Kind{Check, Probe} {
		for _, event := range []string{"eject and relabel", "clear then pass", "end with running probe"} {
			t.Run(fmt.Sprintf("%d/%s", kind, event), func(t *testing.T) {
				red := Build{SHA: "m1", Base: "trunk", Chain: []Member{member(1, "m1")}, Verdict: Failure}
				w := World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: []Build{red}}
				for round := 1; round <= 3; round++ {
					chain, v := red.Chain, Failure
					if round == 2 {
						chain, v = nil, Success
					}
					w.Builds = append(w.Builds, Build{SHA: fmt.Sprint("round", round), Kind: kind, Base: "trunk", Chain: chain, Round: round, Of: "m1", Verdict: v})
				}
				if event != "eject and relabel" {
					w.Builds[1].Verdict = Success
					if kind == Probe {
						w.Builds[1].Kind = Check
					}
				}
				if event == "end with running probe" {
					w.Builds[3].Kind = Probe
					w.Builds[3].Verdict = Pending
				}
				c := Config{Slots: 1, MaxBatch: 1, Probes: kind == Probe}
				compare := func() []Action {
					t.Helper()
					want := Plan(w, c)
					kept := c
					kept.Keep = time.Hour
					got := Plan(w, kept)
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("got %+v want %+v", got, want)
					}
					return got
				}
				apply := func(acts []Action) {
					t.Helper()
					for _, a := range acts {
						switch a.Do {
						case "delete":
							w.Builds = slices.DeleteFunc(w.Builds, func(b Build) bool { return b.SHA == a.SHA })
						case "eject":
							w.PRs = nil
						case "push":
							w.Builds = append(w.Builds, a.Build)
						case "note":
							for i := range w.PRs {
								w.PRs[i].Note = a.Text
							}
						}
					}
				}
				first := compare()
				if event == "eject and relabel" {
					ns, _ := ejections(first)
					if len(ns) != 1 {
						t.Fatalf("no first ejection: %+v", first)
					}
					apply(first)
					apply(compare())
					if len(w.Builds) != 0 {
						t.Fatalf("ended evidence survived: %+v", w.Builds)
					}
					w.PRs = queuedAt(now, 1)
					if ns, _ := ejections(compare()); len(ns) > 0 {
						t.Fatal("old evidence ejected relabelled head")
					}
				} else {
					for _, b := range w.Builds {
						if !slices.ContainsFunc(first, func(a Action) bool { return a.Do == "delete" && a.SHA == b.SHA }) {
							t.Fatalf("ended build %s survived: %+v", b.SHA, first)
						}
					}
					apply(first)
					for i := range w.Builds {
						w.Builds[i].Verdict = Success
					}
					acts := compare()
					if !slices.ContainsFunc(acts, func(a Action) bool { return a.Do == "land" }) {
						t.Fatalf("fresh candidate did not land: %+v", acts)
					}
				}
			})
		}
	}
}

func TestARecordingKeepsTheContextsABuildPassed(t *testing.T) {
	written, err := json.Marshal(Recording{World: World{Builds: []Build{{SHA: "m", Failed: []string{"lint"}, Passed: []string{"apple", "unit"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var rec Recording
	if err := json.Unmarshal(written, &rec); err != nil {
		t.Fatal(err)
	}
	if b := rec.World.Builds[0]; !slices.Equal(b.Passed, []string{"apple", "unit"}) || !slices.Equal(b.Failed, []string{"lint"}) {
		t.Errorf("read back %+v", b)
	}

	var old Recording
	if err := json.Unmarshal([]byte(`{"World":{"Builds":[{"SHA":"m","Failed":["lint"]}]}}`), &old); err != nil {
		t.Fatal(err)
	}
	if b := old.World.Builds[0]; b.Passed != nil || !slices.Equal(b.Failed, []string{"lint"}) {
		t.Errorf("a recording written before Passed read back %+v", b)
	}
}

func TestKeepZeroAddsNothingToARecording(t *testing.T) {
	b, err := json.Marshal(Build{SHA: "m"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"SHA":"m","Kind":0,"Base":"","Chain":null,"Round":0,"Of":"","Verdict":0,"Failed":null,"Pushed":"0001-01-01T00:00:00Z","Started":"0001-01-01T00:00:00Z"}`
	if string(b) != want {
		t.Fatalf("zero build JSON = %s, want %s", b, want)
	}
	c, err := json.Marshal(Config{})
	if err != nil {
		t.Fatal(err)
	}
	want = `{"Slots":0,"MaxBatch":0,"Gather":0,"Probes":false,"Cancels":false,"Timeout":0,"Recheck":0}`
	if string(c) != want {
		t.Fatalf("zero config JSON = %s, want %s", c, want)
	}
}

// asked is a git that notes each pull request it is asked to merge.
type asked struct {
	commits
	merged map[int]bool
}

func (a asked) Merge(parent SHA, pr PR, note string) (SHA, bool) {
	a.merged[pr.Number] = true
	return a.commits.Merge(parent, pr, note)
}

// Git could not merge #2's head this pass. The rest are planned as if #2 were not queued, #2 is
// noted as waiting on git, nobody is ejected, and git is not asked to merge #2 again. A hold of
// its own, or its own check, still says why it waits.
func TestAPullRequestGitCouldNotMergeWaitsAndTheRestArePlannedWithoutIt(t *testing.T) {
	now := time.Date(2026, 11, 14, 17, 0, 0, 0, time.UTC)
	cfg := Config{Slots: 2, MaxBatch: 2, Recheck: 10 * time.Minute}
	git := asked{merged: map[int]bool{}}
	w := World{Now: now, Trunk: "trunk", Repo: git, PRs: queuedAt(now, 1, 2, 3)}
	w.PRs[1].Unmergeable = true
	acts := Plan(w, cfg)
	var rest []Action
	var note string
	for _, a := range acts {
		switch {
		case a.PR == 2 && a.Do == "note":
			note = a.Text
		case a.PR == 2:
			t.Errorf("planned %s of #2, which waits", a.Do)
		default:
			rest = append(rest, a)
		}
	}
	if want := Plan(World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1, 3)}, cfg); !reflect.DeepEqual(rest, want) {
		t.Errorf("planned the rest as\n %v\nwhere without #2 they are\n %v", rest, want)
	}
	if note != "waits: git could not merge it" {
		t.Errorf("noted #2 as %q", note)
	}
	if numbers, _ := ejections(acts); len(numbers) > 0 {
		t.Errorf("ejected %v", numbers)
	}
	if git.merged[2] {
		t.Error("asked git to merge #2 again")
	}

	held, red := w.PRs[1], w.PRs[1]
	held.Wait = "it is labelled hold"
	red.Checks, red.Gate = Failure, "build"
	for _, own := range []PR{held, red} {
		w.PRs[1] = own
		noted := ""
		for _, a := range Plan(w, cfg) {
			if a.PR == 2 && a.Do == "note" {
				noted = a.Text
			}
		}
		if want := "waits: " + cmp.Or(own.Wait, "build failed"); noted != want {
			t.Errorf("noted #2 as %q, where its own hold or check speaks first: %q", noted, want)
		}
	}
}

// redOf is a queue whose candidate of #1 to #k failed, and nothing else.
func redOf(k int) World {
	now := time.Unix(0, 0)
	var chain []Member
	for n := 1; n <= k; n++ {
		chain = append(chain, member(n, fmt.Sprintf("m%d", n)))
	}
	numbers := make([]int, k)
	for i := range numbers {
		numbers[i] = i + 1
	}
	red := Build{SHA: chain[k-1].Merge, Base: "trunk", Chain: chain, Verdict: Failure, Failed: []string{"unit"}, Pushed: now, Started: now}
	return World{Now: now, Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, numbers...), Builds: []Build{red}}
}

// tick plans w and carries out the plan, but for ejections and notes: a pushed build is begun
// at once when begin says so, a deleted one goes, and a landing moves the trunk. A minute passes.
func tick(w *World, c Config, begin bool) []Action {
	acts := Plan(*w, c)
	for _, a := range acts {
		switch a.Do {
		case "push":
			if begin {
				a.Build.Started = w.Now
			}
			w.Builds = append(w.Builds, a.Build)
		case "delete":
			w.Builds = slices.DeleteFunc(w.Builds, func(b Build) bool { return b.SHA == a.SHA })
		case "land":
			w.Trunk = a.SHA
			w.PRs = slices.DeleteFunc(w.PRs, func(pr PR) bool {
				return slices.ContainsFunc(a.Members, func(m Member) bool { return m.Number == pr.Number })
			})
		}
	}
	w.Now = w.Now.Add(time.Minute)
	return acts
}

// round is the prefixes a plan pushed for a round of the red candidate's, highest first, as
// "n: j k".
func round(acts []Action) string {
	var s []string
	for _, a := range acts {
		if a.Do == "push" && a.Build.Round > 0 {
			s = append(s, fmt.Sprintf("%d: %d", a.Build.Round, len(a.Build.Chain)))
		}
	}
	return strings.Join(s, ", ")
}

// begin has CI begin every build of round n, and report sets what each of them says.
func begin(w *World, n int) {
	for i := range w.Builds {
		if w.Builds[i].Round == n {
			w.Builds[i].Started = w.Now
		}
	}
}

func report(w *World, n int, verdict func(j int) Verdict) {
	for i := range w.Builds {
		if b := &w.Builds[i]; b.Round == n {
			b.Started, b.Verdict = w.Now, verdict(len(b.Chain))
		}
	}
}

// roundsOf says the builds are of these rounds, in order.
func roundsOf(shas []SHA, rounds ...int) bool {
	if len(shas) != len(rounds) {
		return false
	}
	for i, n := range rounds {
		if !strings.Contains(shas[i], fmt.Sprintf(`Banyan-Round: %d\n`, n)) {
			return false
		}
	}
	return true
}

// breaks is the verdict of each prefix where pull request b is the one that breaks the build.
func breaks(b int) func(j int) Verdict {
	return func(j int) Verdict {
		if j >= b {
			return Failure
		}
		return Success
	}
}

// pushesRounds plays the first three rounds of a red candidate with its pull requests all
// suspects, each tick but the last with CI yet to begin what the last one pushed, and says
// what each round asked for.
func pushesRounds(t *testing.T, w *World, c Config) []string {
	t.Helper()
	var asked []string
	for n := 1; n <= 3; n++ {
		acts := tick(w, c, false)
		asked = append(asked, round(acts))
		if again := round(tick(w, c, false)); again != "" {
			t.Errorf("pushed %s while CI had not begun round %d", again, n)
		}
		begin(w, n)
	}
	if more := round(tick(w, c, true)); more != "" {
		t.Errorf("pushed %s, a fourth round with none read", more)
	}
	return asked
}

// With probes, #1 and #2 failed together. Each round is the next build of both suspects' tests,
// pushed once CI has begun the one before, before any has reported: both, then #1 alone and the
// trunk, then both again. Whichever of the two breaks the build leaves once its three builds
// have reported, and not before, and the other stays.
func TestWithProbesARedOfTwoIsPutToTheTestAtOnce(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	for breaker := 1; breaker <= 2; breaker++ {
		w := redOf(2)
		asked := pushesRounds(t, &w, c)
		if want := []string{"1: 2, 1: 1", "2: 1, 2: 0", "3: 2, 3: 1"}; !slices.Equal(asked, want) {
			t.Fatalf("#%d breaks it: pushed rounds %q, want %q", breaker, asked, want)
		}
		for n := 1; n <= 3; n++ {
			report(&w, n, breaks(breaker))
			acts := tick(&w, c, true)
			numbers, evidence := ejections(acts)
			if n < 3 && len(numbers) > 0 {
				t.Errorf("#%d breaks it: ejected %v once round %d reported, before its test was whole", breaker, numbers, n)
			}
			if n == 3 && (fmt.Sprint(numbers) != fmt.Sprint([]int{breaker}) || !roundsOf(evidence[0], 2, 1, 3)) {
				t.Errorf("#%d breaks it: ejected %v on %v once its three builds reported", breaker, numbers, evidence)
			}
		}
	}
}

// With probes, #1, #2 and #3 failed together, three slots. The first round probes all three,
// the second each one below, the trunk with them, and the third all three again. The one that
// breaks the build leaves, wherever it stands, and only it.
func TestWithProbesARedOfThreeIsPutToTheTestAtOnce(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 3, Probes: true, Recheck: 10 * time.Minute}
	for breaker := 1; breaker <= 3; breaker++ {
		w := redOf(3)
		asked := pushesRounds(t, &w, c)
		if want := []string{"1: 3, 1: 2, 1: 1", "2: 2, 2: 1, 2: 0", "3: 3, 3: 2, 3: 1"}; !slices.Equal(asked, want) {
			t.Fatalf("#%d breaks it: pushed rounds %q, want %q", breaker, asked, want)
		}
		var ejected []int
		for n := 1; n <= 3; n++ {
			report(&w, n, breaks(breaker))
			numbers, _ := ejections(tick(&w, c, true))
			ejected = append(ejected, numbers...)
		}
		if fmt.Sprint(ejected) != fmt.Sprint([]int{breaker}) {
			t.Errorf("#%d breaks it: ejected %v", breaker, ejected)
		}
	}
}

// With probes, #1 and #3 each break the build, and failed together with #2. The first round
// puts all three to the test, and #1 leaves on its test alone. #2 and #3 are built again
// without it and fail on #3, whose own red finds it: #2 lands and #3 leaves.
func TestWithProbesASecondBreakerInTheSpanLeavesOnItsOwnRed(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 3, Probes: true, Recheck: 10 * time.Minute}
	w := redOf(3)
	verdict := func(b Build) Verdict {
		if slices.ContainsFunc(b.Chain, func(m Member) bool { return m.Number != 2 }) {
			return Failure
		}
		return Success
	}
	var ejected []int
	var asked []string
	for range 40 {
		for i := range w.Builds {
			if b := &w.Builds[i]; b.Verdict == Pending {
				b.Verdict = verdict(*b)
			}
		}
		acts := tick(&w, c, true)
		if r := round(acts); r != "" {
			asked = append(asked, r)
		}
		numbers, _ := ejections(acts)
		ejected = append(ejected, numbers...)
		w.PRs = slices.DeleteFunc(w.PRs, func(pr PR) bool { return slices.Contains(numbers, pr.Number) })
		if len(w.PRs) == 0 {
			break
		}
	}
	if fmt.Sprint(ejected) != "[1 3]" {
		t.Errorf("ejected %v, where #1 and then #3 leave", ejected)
	}
	if len(asked) == 0 || asked[0] != "1: 3, 1: 2, 1: 1" {
		t.Errorf("pushed rounds %q, where the first puts all three to the test", asked)
	}
	if len(w.PRs) > 0 {
		t.Errorf("%+v still queued, where #2 lands", w.PRs)
	}
}

// With probes, #1 breaks the build of #1 and #2, and the second round loses its build of the
// trunk, the pass #1's test wanted. Nobody leaves on the rounds that are left. The trunk is built
// again in a fourth round, pushed while the third runs, #1 in a fifth once the third has
// reported, and #1 leaves on the third, fourth and fifth.
func TestWithProbesARoundThatLostTheTrunksBuildBuildsItAgain(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	w := redOf(2)
	pushesRounds(t, &w, c)
	lost := func(j int) Verdict { return map[bool]Verdict{true: Error, false: Failure}[j == 0] }
	var asked []string
	for n, verdict := range []func(j int) Verdict{breaks(1), lost, breaks(1), breaks(1), breaks(1)} {
		report(&w, n+1, verdict)
		acts := tick(&w, c, true)
		asked = append(asked, round(acts))
		numbers, evidence := ejections(acts)
		if n < 4 && len(numbers) > 0 {
			t.Errorf("ejected %v on %v once round %d reported", numbers, evidence, n+1)
		}
		if n == 4 && (fmt.Sprint(numbers) != "[1]" || !roundsOf(evidence[0], 4, 3, 5)) {
			t.Errorf("ejected %v on %v once round 5 reported, where #1 leaves on rounds 3, 4 and 5", numbers, evidence)
		}
	}
	if want := []string{"", "4: 0", "5: 1", "", ""}; !slices.Equal(asked, want) {
		t.Errorf("pushed rounds %q, want %q", asked, want)
	}
}

// With probes, #1 and #2 failed together, and #2's label comes off while their rounds build.
// Nobody leaves: the rounds go, and #1 is built again alone.
func TestWithProbesAPullRequestLeavingMidTestEndsTheRounds(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	w := redOf(2)
	pushesRounds(t, &w, c)
	report(&w, 1, breaks(2))
	w.PRs = w.PRs[:1]
	acts := tick(&w, c, true)
	if numbers, _ := ejections(acts); len(numbers) > 0 {
		t.Errorf("ejected %v, where #2 left by itself", numbers)
	}
	if slices.ContainsFunc(w.Builds, func(b Build) bool { return b.Round > 0 }) {
		t.Errorf("the rounds stand after #2 left: %+v", w.Builds)
	}
	if !slices.ContainsFunc(acts, func(a Action) bool { return a.Do == "push" && a.Build.Kind == Candidate && len(a.Build.Chain) == 1 }) {
		t.Errorf("planned %+v, where #1 is built again alone", acts)
	}
}

// With probes, #1 and #2 failed together, and a round's probe of both passes: the red was a
// flake. Where that is the first round, the second and third are already building, and nothing
// more is pushed while they run. Once they report, one whole build of the red tree decides, and
// nobody leaves on the rounds before it, though #1 alone failed, the trunk passed and #1 alone
// failed again. It passes, and the red candidate is let go.
func TestWithProbesARedThatWasAFlakeIsDecidedByAWholeBuild(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	onlyBoth := func(j int) Verdict { return map[bool]Verdict{true: Success, false: Failure}[j == 2] }
	for name, rounds := range map[string][3]func(j int) Verdict{
		"all pass after":                 {breaks(3), breaks(3), breaks(3)},
		"#1 fails after":                 {onlyBoth, breaks(1), breaks(1)},
		"both pass where #1's test ends": {breaks(1), breaks(1), onlyBoth},
	} {
		w := redOf(2)
		pushesRounds(t, &w, c)
		report(&w, 1, rounds[0])
		if acts := tick(&w, c, true); round(acts) != "" {
			t.Errorf("%s: pushed %s while the second and third rounds run", name, round(acts))
		}
		var acts []Action
		for n := 2; n <= 3; n++ {
			report(&w, n, rounds[n-1])
			acts = tick(&w, c, true)
			if numbers, evidence := ejections(acts); len(numbers) > 0 {
				t.Errorf("%s: ejected %v on %v, where probes passed on the red tree", name, numbers, evidence)
			}
		}
		var whole []string
		for _, a := range acts {
			if a.Do == "push" {
				whole = append(whole, fmt.Sprintf("kind %d, round %d of %d", a.Build.Kind, a.Build.Round, len(a.Build.Chain)))
			}
		}
		if want := fmt.Sprintf("[kind %d, round 4 of 2]", Check); fmt.Sprint(whole) != want {
			t.Errorf("%s: pushed %v, want %s: one whole build of the red tree", name, whole, want)
			continue
		}
		report(&w, 4, breaks(3))
		acts = tick(&w, c, true)
		if numbers, _ := ejections(acts); len(numbers) > 0 {
			t.Errorf("%s: ejected %v once the red tree passed whole", name, numbers)
		}
		if slices.ContainsFunc(w.Builds, func(b Build) bool { return b.Round > 0 }) {
			t.Errorf("%s: the rounds of a red tree that passed whole are still standing: %+v", name, w.Builds)
		}
	}
}

// With probes, #1 and #2 failed together, and the first round's probe of both passes while #1
// alone fails. Rounds still building when that is read can start the rounds over before any
// whole build: #1 alone passes and then fails again, or the trunk itself fails. Nobody leaves on
// the rounds before, and the rounds begin again: both suspects' tests at once, or, on a red
// trunk, the trunk and the red tree once the recheck is due.
func TestWithProbesRoundsThatOutrunAFlakeStartOver(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	onlyBoth := func(j int) Verdict { return map[bool]Verdict{true: Success, false: Failure}[j == 2] }
	for name, tc := range map[string]struct {
		second  func(j int) Verdict
		recheck bool
		next    string
	}{
		"#1 passes, then fails": {breaks(3), false, "4: 2, 4: 1"},
		"the trunk fails":       {breaks(0), true, "4: 0, 4: 2"},
	} {
		w := redOf(2)
		pushesRounds(t, &w, c)
		var ejected []int
		var last []Action
		for n, verdict := range []func(j int) Verdict{onlyBoth, tc.second, breaks(1)} {
			report(&w, n+1, verdict)
			last = tick(&w, c, true)
			numbers, _ := ejections(last)
			ejected = append(ejected, numbers...)
		}
		if tc.recheck {
			if asked := round(last); asked != "" {
				t.Errorf("%s: pushed %q before the recheck", name, asked)
			}
			w.Now = w.Now.Add(c.Recheck)
			last = tick(&w, c, true)
		}
		if len(ejected) > 0 {
			t.Errorf("%s: ejected %v", name, ejected)
		}
		if asked := round(last); asked != tc.next {
			t.Errorf("%s: pushed %q, want %q", name, asked, tc.next)
		}
	}
}

// With probes, #1 and #2 failed together, and the trunk itself fails: the second round's build
// of it, its first, fails. Nobody leaves, whether the first round reported before the trunk's
// build or not, and once the third round reports too. The trunk is held, and after the recheck
// the rounds ask the trunk and the red tree again.
func TestWithProbesATrunkFoundRedInTheSecondRoundBlamesNobody(t *testing.T) {
	c := Config{Slots: 3, MaxBatch: 2, Probes: true, Recheck: 10 * time.Minute}
	red := breaks(0)
	for _, trunkFirst := range []bool{false, true} {
		w := redOf(2)
		pushesRounds(t, &w, c)
		var ejected []int
		if trunkFirst {
			report(&w, 2, red)
		} else {
			report(&w, 1, red)
			for i := range w.Builds {
				if b := &w.Builds[i]; b.Round == 2 && len(b.Chain) > 0 {
					b.Verdict = Failure
				}
			}
			numbers, _ := ejections(tick(&w, c, true))
			ejected = append(ejected, numbers...)
		}
		for n := 1; n <= 3; n++ {
			report(&w, n, red)
			numbers, _ := ejections(tick(&w, c, true))
			ejected = append(ejected, numbers...)
		}
		if len(ejected) > 0 {
			t.Errorf("trunk first %v: ejected %v, where the trunk itself fails", trunkFirst, ejected)
		}
		var notes []string
		for _, a := range tick(&w, c, true) {
			if a.Do == "push" {
				t.Errorf("trunk first %v: pushed %+v before the recheck", trunkFirst, a.Build)
			}
			if a.Do == "note" {
				notes = append(notes, a.Text)
			}
		}
		if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, redTrunk) }) {
			t.Errorf("trunk first %v: notes %q, where both wait on the red trunk", trunkFirst, notes)
		}
		w.Now = w.Now.Add(c.Recheck)
		if asked := round(tick(&w, c, true)); asked != "4: 0, 4: 2" {
			t.Errorf("trunk first %v: after the recheck pushed %q, want the trunk and the red tree", trunkFirst, asked)
		}
	}
}

// With probes and two slots, #1, #2 and #3 failed together: three suspects are more than two
// slots put to the test at once, so the first round narrows them, and the next waits for it to
// report.
func TestWithProbesASpanWiderThanTheSlotsIsNarrowedFirst(t *testing.T) {
	c := Config{Slots: 2, MaxBatch: 3, Probes: true, Recheck: 10 * time.Minute}
	w := redOf(3)
	if asked := round(tick(&w, c, true)); asked != "1: 1, 1: 2, 1: 0" {
		t.Errorf("pushed %q, want the interior prefixes and the trunk", asked)
	}
	if asked := round(tick(&w, c, true)); asked != "" {
		t.Errorf("pushed %q while the narrowing round runs", asked)
	}
}
