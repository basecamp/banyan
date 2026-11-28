package queue

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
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

// ticks is a queue played tick by tick: each world is the last one with the planner's own
// pushes, deletes, landings and ejections applied, and whatever CI said since. Its git
// remembers what was pushed, so a build begun again is a new commit. While held, CI begins
// none of the builds it is pushed.
type ticks struct {
	t    *testing.T
	w    World
	c    Config
	seen map[SHA]bool
	acts [][]Action
	held bool
}

func (s *ticks) Merge(parent SHA, pr PR, note string) (SHA, bool) {
	return commits{}.Merge(parent, pr, note)
}
func (s *ticks) Mark(parent SHA, note string) SHA { return commits{}.Mark(parent, note) }
func (s *ticks) Seen(sha SHA) bool                { return s.seen[sha] }

var probing = Config{Slots: 2, MaxBatch: 3, Probes: true, Timeout: 90 * time.Minute, Recheck: 10 * time.Minute}

func newTicks(t *testing.T, numbers ...int) *ticks {
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	s := &ticks{t: t, c: probing, seen: map[SHA]bool{}}
	s.w = World{Now: now, Trunk: "trunk", Repo: s, PRs: queuedAt(now.Add(-time.Hour), numbers...)}
	return s
}

// tick plans the world a minute on, and applies what the plan says. CI begins every build
// it is pushed at once, unless held. A probe reads back the contexts its commit names.
func (s *ticks) tick() []Action {
	s.w.Now = s.w.Now.Add(time.Minute)
	acts := Plan(s.w, s.c)
	for _, a := range acts {
		switch a.Do {
		case "push":
			b := a.Build
			if !s.held {
				b.Started = s.w.Now
			}
			if b.Kind == Probe {
				b.Runs = asked(b.SHA)
			}
			s.seen[b.SHA] = true
			s.w.Builds = append(s.w.Builds, b)
		case "delete":
			s.w.Builds = slices.DeleteFunc(s.w.Builds, func(b Build) bool { return b.SHA == a.SHA })
		case "land":
			s.w.Trunk = a.SHA
			s.w.Builds = slices.DeleteFunc(s.w.Builds, func(b Build) bool { return b.SHA == a.SHA })
			s.w.PRs = slices.DeleteFunc(s.w.PRs, func(pr PR) bool {
				return slices.ContainsFunc(a.Members, func(m Member) bool { return m.Number == pr.Number })
			})
		case "eject":
			s.w.PRs = slices.DeleteFunc(s.w.PRs, func(pr PR) bool { return pr.Number == a.PR })
		}
	}
	s.acts = append(s.acts, acts)
	return acts
}

// candidate is the first candidate of the pull requests named that stands.
func (s *ticks) candidate(numbers ...int) Build {
	s.t.Helper()
	for _, b := range s.w.Builds {
		if b.Kind == Candidate && b.Round == 0 && fmt.Sprint(chainNumbers(b.Chain)) == fmt.Sprint(numbers) {
			return b
		}
	}
	s.t.Fatalf("no candidate of %v stands: %+v", numbers, s.w.Builds)
	return Build{}
}

// fail says the build failed on the jobs named, as CI reads it now.
func (s *ticks) fail(sha SHA, jobs ...string) {
	for i, b := range s.w.Builds {
		if b.SHA == sha {
			s.w.Builds[i].Verdict, s.w.Builds[i].Failed = Failure, jobs
		}
	}
}

// begin says CI has begun the build.
func (s *ticks) begin(sha SHA) {
	for i, b := range s.w.Builds {
		if b.SHA == sha {
			s.w.Builds[i].Started = s.w.Now
		}
	}
}

// asked is the contexts a probe's commit names, as git reads them back: a message loses the
// whitespace at its end, which is the end of its last trailer.
func asked(sha SHA) []string {
	note, err := strconv.Unquote(sha[strings.LastIndex(sha, `,"`)+1 : len(sha)-1])
	if err != nil {
		panic(err)
	}
	runs := []string{}
	for _, l := range strings.Split(strings.TrimSpace(note), "\n") {
		if context, ok := strings.CutPrefix(l, "Banyan-Probe-Failed: "); ok {
			runs = append(runs, context)
		}
	}
	return runs
}

// evidence is the round's builds pushed among the actions.
func evidence(acts []Action) (builds []Build) {
	for _, a := range acts {
		if a.Do == "push" && a.Build.Round > 0 {
			builds = append(builds, a.Build)
		}
	}
	return builds
}

// ci reports on every build still running but the one named: it fails a build on the jobs
// fails names for it, and passes it where they are none.
func (s *ticks) ci(except SHA, fails func(Build) []string) {
	for i, b := range s.w.Builds {
		if b.SHA == except || b.Verdict != Pending {
			continue
		}
		s.w.Builds[i].Verdict, s.w.Builds[i].Failed = Success, nil
		if jobs := fails(b); len(jobs) > 0 {
			s.w.Builds[i].Verdict, s.w.Builds[i].Failed = Failure, jobs
		}
	}
}

func chainNumbers(chain []Member) (ns []int) {
	for _, m := range chain {
		ns = append(ns, m.Number)
	}
	return ns
}

// ran says CI ran job on the build, by what its commit says: a whole build runs every job,
// and a probe the jobs its note names.
func ran(b Build, job string) bool {
	return b.Kind != Probe || strings.Contains(b.SHA, "Banyan-Probe-Failed: "+job)
}

// breaks fails a build that holds the culprit on job, where it ran it.
func breaks(culprit int, job string) func(Build) []string {
	return func(b Build) []string {
		if slices.ContainsFunc(b.Chain, func(m Member) bool { return m.Number == culprit }) && ran(b, job) {
			return []string{job}
		}
		return nil
	}
}

func (s *ticks) outcome() (landed []int, ejected []int) {
	for _, acts := range s.acts {
		for _, a := range acts {
			switch a.Do {
			case "land":
				landed = append(landed, chainNumbers(a.Members)...)
			case "eject":
				ejected = append(ejected, a.PR)
			}
		}
	}
	slices.Sort(landed)
	return landed, ejected
}

// pushed is every build the queue pushed, by its SHA.
func (s *ticks) pushed() map[SHA]Build {
	builds := map[SHA]Build{}
	for _, acts := range s.acts {
		for _, a := range acts {
			if a.Do == "push" {
				builds[a.Build.SHA] = a.Build
			}
		}
	}
	return builds
}

// differ is the evidence of each ejection whose builds did not all run the same jobs.
func (s *ticks) differ(jobs ...string) (bad [][]SHA) {
	builds := s.pushed()
	for _, acts := range s.acts {
		for _, a := range acts {
			if a.Do == "eject" && slices.ContainsFunc(jobs, func(j string) bool {
				return slices.ContainsFunc(a.Evidence, func(sha SHA) bool { return ran(builds[sha], j) != ran(builds[a.Evidence[0]], j) })
			}) {
				bad = append(bad, a.Evidence)
			}
		}
	}
	return bad
}

// pushedRound is the prefixes of the red candidate's round pushed on the tick, with the jobs each
// probe among them ran, as "1:linux,mac" and a whole build as "1:whole".
func pushedRound(acts []Action, of SHA, jobs ...string) (out []string) {
	for _, a := range acts {
		if a.Do != "push" || a.Build.Round == 0 || a.Build.Of != of {
			continue
		}
		var ran []string
		for _, j := range jobs {
			if strings.Contains(a.Build.SHA, "Banyan-Probe-Failed: "+j) {
				ran = append(ran, j)
			}
		}
		if a.Build.Kind != Probe {
			ran = []string{"whole"}
		}
		out = append(out, fmt.Sprintf("%d:%s", len(a.Build.Chain), strings.Join(ran, ",")))
	}
	return out
}

// #1 breaks mac. The candidate of #1 and #2 reads failed on linux, a flake, and two ticks later
// on linux and mac. Its first probes ran linux alone, and a pass among them says nothing of a
// failure on mac. Where linux flakes once more on #2's first probe, #2's test would read: #1
// and #2 failed on linux, #1 alone passed running linux alone, and #1 and #2 failed again on
// mac. It is not read so, and only #1 leaves, as it does where linux does not flake again.
func TestAPassThatRanFewerJobsThanTheRedFailedOnBlamesNobody(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flakes int
	}{
		{"linux flakes once more", 1},
		{"linux does not flake again", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTicks(t, 1, 2)
			s.c.MaxBatch = 2
			s.tick()
			c := s.candidate(1, 2)
			s.fail(c.SHA, "linux")
			flakes := tc.flakes
			for i := 1; i < 30; i++ {
				s.tick()
				if i == 3 {
					s.fail(c.SHA, "linux", "mac")
				}
				s.ci(c.SHA, func(b Build) []string {
					if b.Kind == Probe && len(b.Chain) == 2 && flakes > 0 && !ran(b, "mac") {
						flakes--
						return []string{"linux"}
					}
					return breaks(1, "mac")(b)
				})
			}
			if flakes > 0 {
				t.Fatalf("linux flaked %d times fewer than the case says", flakes)
			}
			if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[2] [1]" {
				t.Errorf("landed %v and ejected %v, where #2 lands and only #1 leaves", landed, ejected)
			}
			if bad := s.differ("linux", "mac"); len(bad) > 0 {
				t.Errorf("ejected on %v, whose builds ran different jobs", bad)
			}
		})
	}
}

// #1 of three breaks mac. The candidate reads failed on linux, and its first round of probes,
// running linux alone, all pass. By the tick that reads them the candidate has failed on mac
// too, so they clear nobody: the round that tick pushes spans every suspect again, the trunk
// alone included, rather than putting #3 to a test on their pass. #1 leaves on probes that ran
// both, and #2 and #3 land.
func TestAPassThatRanFewerJobsClearsNothing(t *testing.T) {
	s := newTicks(t, 1, 2, 3)
	s.tick()
	c := s.candidate(1, 2, 3)
	s.fail(c.SHA, "linux")
	var grown []string
	for i := 1; i < 40; i++ {
		acts := s.tick()
		if i == 2 {
			grown = pushedRound(acts, c.SHA, "linux", "mac")
		}
		if i == 1 {
			s.fail(c.SHA, "linux", "mac")
		}
		s.ci(c.SHA, breaks(1, "mac"))
	}
	if want := "[1:linux,mac 2:linux,mac 0:linux,mac]"; fmt.Sprint(grown) != want {
		t.Errorf("the tick that read the mac failure pushed %v, want %s", grown, want)
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[2 3] [1]" {
		t.Errorf("landed %v and ejected %v, where #2 and #3 land and #1 leaves", landed, ejected)
	}
	if bad := s.differ("linux", "mac"); len(bad) > 0 {
		t.Errorf("ejected on %v, whose builds ran different jobs", bad)
	}
}

// #1 breaks mac, and its candidate reads failed on linux. A probe of #1's tree, running linux
// alone, passes, and by the tick that reads it the candidate has failed on mac too. That pass
// is no reading of a flake, so no whole build of the red tree is pushed: the next probe runs
// both, fails, and #1 leaves.
func TestProbesThatPassedRunningFewerJobsAreNoFlake(t *testing.T) {
	s := newTicks(t, 1)
	s.tick()
	c := s.candidate(1)
	s.fail(c.SHA, "linux")
	var grown []string
	for i := 1; i < 20; i++ {
		acts := s.tick()
		if i == 2 {
			grown = pushedRound(acts, c.SHA, "linux", "mac")
		}
		s.ci(c.SHA, breaks(1, "mac"))
		if i == 1 {
			s.fail(c.SHA, "linux", "mac")
		}
	}
	if fmt.Sprint(grown) != "[1:linux,mac]" {
		t.Errorf("the tick that read the mac failure pushed %v, where #1's tree is probed on both", grown)
	}
	for _, b := range s.pushed() {
		if b.Kind == Check {
			t.Errorf("pushed a whole build of %v in round %d, where no probe that ran mac passed", chainNumbers(b.Chain), b.Round)
		}
	}
	if _, ejected := s.outcome(); fmt.Sprint(ejected) != "[1]" {
		t.Errorf("ejected %v, where #1 leaves", ejected)
	}
}

// #2 of three breaks windows. The candidate reads failed on linux, then on mac too, then on
// windows too, and each tick that reads the longer list pushes a round that runs all of it.
// #2 leaves, #1 and #3 land, and the queue is empty.
func TestAListThatGrowsTwiceIsJudgedOnTheLast(t *testing.T) {
	s := newTicks(t, 1, 2, 3)
	s.tick()
	c := s.candidate(1, 2, 3)
	s.fail(c.SHA, "linux")
	jobs := []string{"linux", "mac", "windows"}
	grows := map[int][]string{1: jobs[:2], 3: jobs}
	for i := 1; i < 60; i++ {
		acts := s.tick()
		if read := grows[i-1]; read != nil {
			want := strings.Join(read, ",")
			pushed := pushedRound(acts, c.SHA, jobs...)
			if len(pushed) == 0 || slices.ContainsFunc(pushed, func(p string) bool { return !strings.HasSuffix(p, ":"+want) }) {
				t.Errorf("the tick that read the failure on %s pushed %v, where each probe runs all of it", want, pushed)
			}
		}
		if read := grows[i]; read != nil {
			s.fail(c.SHA, read...)
		}
		s.ci(c.SHA, breaks(2, "windows"))
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[1 3] [2]" {
		t.Errorf("landed %v and ejected %v, where #1 and #3 land and #2 leaves", landed, ejected)
	}
	if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
		t.Errorf("the queue still holds %v and builds %+v", s.w.PRs, s.w.Builds)
	}
	if bad := s.differ(jobs...); len(bad) > 0 {
		t.Errorf("ejected on %v, whose builds ran different jobs", bad)
	}
}

// #1 breaks mac, and its candidate reads failed on linux. Two rounds of #1's test are out,
// running linux alone, when the candidate fails on mac too. The tick that reads it pushes the
// next round at once, running both, without waiting for them, as it does where three are out
// and the rounds have gone as far past the last one read as they may. When they report, #1's
// tree passing on linux alone among them, none is read: no whole build of the red tree is
// pushed on that pass, and #1 leaves on builds pushed since.
func TestRoundsOutWhenTheListGrowsAreNotRead(t *testing.T) {
	for _, rounds := range []int{2, 3} {
		t.Run(fmt.Sprint(rounds, " out"), func(t *testing.T) {
			s := newTicks(t, 1)
			s.tick()
			c := s.candidate(1)
			s.fail(c.SHA, "linux")
			for range rounds {
				s.tick()
			}
			out := map[SHA]bool{}
			for _, b := range s.w.Builds {
				if b.Round > 0 {
					out[b.SHA] = true
				}
			}
			if len(out) != rounds {
				t.Fatalf("%d rounds' builds are out, want %d: %+v", len(out), rounds, s.w.Builds)
			}
			s.fail(c.SHA, "linux", "mac")
			if pushed := pushedRound(s.tick(), c.SHA, "linux", "mac"); fmt.Sprint(pushed) != "[1:linux,mac]" {
				t.Errorf("the tick that read the mac failure pushed %v, where #1's test begins again at once on both", pushed)
			}
			for range 20 {
				s.ci(c.SHA, breaks(1, "mac"))
				s.tick()
			}
			for _, b := range s.pushed() {
				if b.Kind == Check {
					t.Errorf("pushed a whole build of %v in round %d, on a pass that ran linux alone", chainNumbers(b.Chain), b.Round)
				}
			}
			for _, acts := range s.acts {
				for _, a := range acts {
					if a.Do == "eject" && slices.ContainsFunc(a.Evidence, func(sha SHA) bool { return out[sha] }) {
						t.Errorf("ejected #%d on %v, which holds a round pushed before the list grew", a.PR, a.Evidence)
					}
				}
			}
			if _, ejected := s.outcome(); fmt.Sprint(ejected) != "[1]" {
				t.Errorf("ejected %v, where #1 leaves", ejected)
			}
		})
	}
}

// #1's candidate failed on linux, and a probe of its tree passed. Where the probe was recorded
// before probes said what they ran, it is taken to have run linux, as it was: the pass reads
// as a flake and a whole build of the tree decides. Where it was asked to run nothing, as one
// pushed while the candidate had named no job, it says nothing of linux, and #1's tree is
// probed again; of a candidate that still names no job it says all there is, as before. Each
// holds through a recording's JSON. Where probes are off, what a probe ran still counts: one
// of the trunk alone that failed and says nothing of what it ran says the trunk is red, and
// one asked to run nothing says nothing, so a whole build of #1's tree is pushed.
func TestAProbeThatSaysNothingOfWhatItRanIsNotOneAskedToRunNothing(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	one := []Member{member(1, "m1")}
	plan := func(c Config, failed, runs []string, probed []Member, v Verdict) (pushed, decoded []string) {
		w := World{Now: now.Add(time.Hour), Trunk: "trunk", PRs: queuedAt(now, 1),
			Builds: []Build{
				{SHA: "m1", Base: "trunk", Chain: one, Verdict: Failure, Failed: failed, Pushed: now, Started: now},
				{SHA: "p1", Kind: Probe, Base: "trunk", Chain: probed, Round: 1, Of: "m1", Verdict: v, Runs: runs, Pushed: now, Started: now},
			}}
		data, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		var read World
		if err := json.Unmarshal(data, &read); err != nil {
			t.Fatal(err)
		}
		read.Repo = commits{}
		for _, a := range Plan(read, c) {
			switch a.Do {
			case "push":
				pushed = append(pushed, fmt.Sprintf("kind %d of %d", a.Build.Kind, len(a.Build.Chain)))
			case "note":
				if !c.Probes {
					pushed = append(pushed, a.Text)
				}
			}
		}
		return pushed, read.Builds[1].Runs
	}
	linux := []string{"linux"}
	absent, runs := plan(probing, linux, nil, one, Success)
	if runs != nil {
		t.Errorf("a probe with no list read back as running %#v, where it says nothing", runs)
	}
	if want := fmt.Sprintf("[kind %d of 1]", Check); fmt.Sprint(absent) != want {
		t.Errorf("a probe that says nothing of what it ran pushed %v, want %s: a whole build, as before", absent, want)
	}
	empty, runs := plan(probing, linux, []string{}, one, Success)
	if runs == nil || len(runs) != 0 {
		t.Errorf("a probe asked to run nothing read back as running %#v, where it is an empty list", runs)
	}
	if want := fmt.Sprintf("[kind %d of 1]", Probe); fmt.Sprint(empty) != want {
		t.Errorf("a probe asked to run nothing pushed %v, want %s: #1's tree probed again on linux", empty, want)
	}
	if covering, _ := plan(probing, linux, linux, one, Success); fmt.Sprint(covering) != fmt.Sprint(absent) {
		t.Errorf("a probe that ran linux pushed %v, where one that says nothing pushed %v", covering, absent)
	}
	said, _ := plan(probing, nil, nil, one, Success)
	if nothing, _ := plan(probing, nil, []string{}, one, Success); fmt.Sprint(nothing) != fmt.Sprint(said) {
		t.Errorf("a probe asked to run nothing of a candidate that named no job pushed %v, where one that says nothing pushed %v", nothing, said)
	}
	off := probing
	off.Probes = false
	red := fmt.Sprintf("[kind %d of 0 kind %d of 1 waits: %s]", Check, Check, redTrunk)
	if said, _ = plan(off, linux, nil, nil, Failure); fmt.Sprint(said) != red {
		t.Errorf("with probes off, a failed probe of the trunk that says nothing of what it ran did %v, want %s", said, red)
	}
	none := fmt.Sprintf("[kind %d of 1 waits: %s]", Check, suspected)
	if unsaid, _ := plan(off, linux, []string{}, nil, Failure); fmt.Sprint(unsaid) != none {
		t.Errorf("with probes off, a failed probe of the trunk asked to run nothing did %v, want %s", unsaid, none)
	}
}

// passing is a CI where every build passes.
func passing(Build) []string { return nil }

// #1 is innocent, and CI is out: whatever it begins fails on linux and mac. Its candidate
// failed on linux, and so did round 1's probe of #1. Round 2's probe, of the trunk alone, waits
// for CI to begin it when the candidate fails on mac too, and probes stay on or are turned off.
// Round 2 says nothing of the longer list, but it is still the round before, so no round goes
// out in the outage. CI recovers, round 2 begins and passes, and mac, retried, passes, so the
// candidate's list is linux alone again. The tick after pushes round 3 on what that list says:
// #1 on linux, then whole on its pass, or whole at once where probes are off. Nobody leaves,
// #1 lands, and the queue is empty.
func TestNoRoundGoesOutBeforeTheRoundBeforeBeginsThoughItDoesNotCount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		probes bool
		want   string
	}{
		{"probes stay on", true, "[[] [1:linux] [1:whole] []]"},
		{"probes off before round 3", false, "[[] [1:whole] [] []]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTicks(t, 1)
			s.tick()
			c := s.candidate(1)
			s.fail(c.SHA, "linux")
			jobs := []string{"linux", "mac"}
			one := evidence(s.tick())
			s.fail(one[0].SHA, "linux")
			s.held = true
			two := evidence(s.tick())
			s.held = false
			if len(two) != 1 || len(two[0].Chain) != 0 {
				t.Fatalf("round 2 pushed %+v, want the trunk alone", two)
			}
			s.fail(c.SHA, "linux", "mac")
			s.c.Probes = tc.probes
			var ticks [][]string
			acts := s.tick()
			ticks = append(ticks, pushedRound(acts, c.SHA, jobs...))
			for _, b := range evidence(acts) {
				s.fail(b.SHA, "linux", "mac")
			}
			s.begin(two[0].SHA)
			s.ci(c.SHA, passing)
			s.fail(c.SHA, "linux")
			for range 20 {
				ticks = append(ticks, pushedRound(s.tick(), c.SHA, jobs...))
				s.ci(c.SHA, passing)
			}
			if got := fmt.Sprint(ticks[:4]); got != tc.want {
				t.Errorf("the tick in the outage and the three after it pushed %s, want %s", got, tc.want)
			}
			if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[1] []" {
				t.Errorf("landed %v and ejected %v, where #1 lands", landed, ejected)
			}
			if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
				t.Errorf("the queue still holds %d pull requests and %d builds", len(s.w.PRs), len(s.w.Builds))
			}
		})
	}
}

// #1 is innocent. Its candidate failed on linux, and round 1 probes #1 on linux. The candidate
// fails on mac too, and round 2 probes #1 on both, waiting for CI to begin it. Mac, retried,
// passes, and round 1 passes: a flake, by the list that stands, which a whole build of #1's tree
// decides. Round 2 says nothing of linux alone, but it is the round before, so the whole build
// waits for CI to begin it and goes out on the tick after. #1 lands, and the queue is empty.
func TestAWholeBuildOnAFlakeWaitsForTheRoundBeforeToBegin(t *testing.T) {
	s := newTicks(t, 1)
	s.tick()
	c := s.candidate(1)
	s.fail(c.SHA, "linux")
	jobs := []string{"linux", "mac"}
	ticks := [][]string{pushedRound(s.tick(), c.SHA, jobs...)}
	s.fail(c.SHA, "linux", "mac")
	s.held = true
	acts := s.tick()
	s.held = false
	ticks = append(ticks, pushedRound(acts, c.SHA, jobs...))
	two := evidence(acts)
	if len(two) != 1 {
		t.Fatalf("round 2 pushed %d builds, want one", len(two))
	}
	s.fail(c.SHA, "linux")
	for i := range 20 {
		s.ci(two[0].SHA, passing)
		if i == 2 {
			s.begin(two[0].SHA)
		}
		ticks = append(ticks, pushedRound(s.tick(), c.SHA, jobs...))
	}
	if want := "[[1:linux] [1:linux,mac] [] [] [1:whole] [] []]"; fmt.Sprint(ticks[:7]) != want {
		t.Errorf("the ticks pushed %v, want %s", ticks[:7], want)
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[1] []" {
		t.Errorf("landed %v and ejected %v, where #1 lands", landed, ejected)
	}
	if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
		t.Errorf("the queue still holds %d pull requests and %d builds", len(s.w.PRs), len(s.w.Builds))
	}
}

// #1 breaks mac. Its candidate failed on linux, and a round waits for CI to begin it when the
// candidate fails on mac too, and then on windows. No round goes out until CI begins it, and the
// tick after it does pushes one on all three. Where round 1, on linux, has begun and round 2, on
// both, waits, the candidate's list is linux again: round 1 counts and runs, and round 3 waits
// for round 2 all the same, then probes #1 on linux, as round 2 gives no test a build. #1
// leaves, and the queue is empty.
func TestAListThatGrowsPastARoundNotBegunWaitsForIt(t *testing.T) {
	jobs := []string{"linux", "mac", "windows"}
	for _, tc := range []struct {
		name string
		want string
	}{
		{"nothing running", "[[1:linux] [] [] [1:linux,mac,windows]]"},
		{"round 1 running", "[[1:linux] [1:linux,mac] [] [] [1:linux]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTicks(t, 1)
			s.tick()
			c := s.candidate(1)
			s.fail(c.SHA, "linux")
			running := tc.name == "round 1 running"
			s.held = !running
			acts := s.tick()
			s.held = false
			ticks := [][]string{pushedRound(acts, c.SHA, jobs...)}
			waiting := evidence(acts)
			s.fail(c.SHA, "linux", "mac")
			if running {
				s.held = true
				acts = s.tick()
				s.held = false
				ticks = append(ticks, pushedRound(acts, c.SHA, jobs...))
				waiting = evidence(acts)
				s.fail(c.SHA, "linux")
			}
			ticks = append(ticks, pushedRound(s.tick(), c.SHA, jobs...))
			if !running {
				s.fail(c.SHA, "linux", "mac", "windows")
			}
			ticks = append(ticks, pushedRound(s.tick(), c.SHA, jobs...))
			for _, b := range waiting {
				s.begin(b.SHA)
			}
			ticks = append(ticks, pushedRound(s.tick(), c.SHA, jobs...))
			if fmt.Sprint(ticks) != tc.want {
				t.Errorf("the ticks pushed %v, want %s", ticks, tc.want)
			}
			for range 40 {
				s.ci(c.SHA, breaks(1, "mac"))
				s.tick()
			}
			if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[] [1]" {
				t.Errorf("landed %v and ejected %v, where #1 leaves", landed, ejected)
			}
			if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
				t.Errorf("the queue still holds %d pull requests and %d builds", len(s.w.PRs), len(s.w.Builds))
			}
		})
	}
}

// #1 breaks mac. Its candidate failed on linux, and round 1, a probe of #1 on linux, waits for
// CI to begin it when the candidate fails on mac too. CI never does. Once it has outlived the
// timeout the rounds go on, as they do past a lost build that counts: the next is round 3, on
// both, and no test reaches across round 2. #1 leaves, and the queue is empty.
func TestARoundNotBegunThatDoesNotCountIsLostAtTheTimeout(t *testing.T) {
	s := newTicks(t, 1)
	s.tick()
	c := s.candidate(1)
	s.fail(c.SHA, "linux")
	s.held = true
	first := evidence(s.tick())
	s.held = false
	if len(first) != 1 {
		t.Fatalf("round 1 pushed %d builds, want one", len(first))
	}
	s.fail(c.SHA, "linux", "mac")
	waited := 0
	var next []Build
	for next == nil && waited < 120 {
		if next = evidence(s.tick()); next == nil {
			waited++
		}
	}
	if late := s.w.Now.Sub(first[0].Pushed); len(next) != 1 || next[0].Round != 3 || late <= s.c.Timeout || late > s.c.Timeout+time.Minute {
		t.Fatalf("after %v, %d ticks with no push, pushed %+v, want round 3 once round 1 outlived the timeout", late, waited, next)
	}
	if got := fmt.Sprint(next[0].Runs); got != "[linux mac]" {
		t.Errorf("round 3 runs %s, want [linux mac]", got)
	}
	for range 40 {
		s.ci(first[0].SHA, breaks(1, "mac"))
		s.tick()
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[] [1]" {
		t.Errorf("landed %v and ejected %v, where #1 leaves", landed, ejected)
	}
	if len(s.w.PRs) > 0 {
		t.Errorf("the queue still holds %v", s.w.PRs)
	}
}

// #1 breaks linux, and the candidate of #1 and #2 fails on a context whose name ends in a
// space. Git reads the last trailer of a probe's commit back without it. The probes of the
// first round wait for CI to begin them, and a tick on the unchanged world pushes nothing.
// #1 leaves, and #2 lands.
func TestAContextWhoseNameEndsInASpaceIsTheOneAProbeRan(t *testing.T) {
	s := newTicks(t, 1, 2)
	s.tick()
	c := s.candidate(1, 2)
	s.fail(c.SHA, "linux ")
	s.held = true
	first := evidence(s.tick())
	if len(first) == 0 {
		t.Fatal("the red candidate's first round pushed nothing")
	}
	if again := evidence(s.tick()); len(again) > 0 {
		t.Errorf("a tick on the unchanged world pushed %d more builds", len(again))
	}
	s.held = false
	for _, b := range first {
		s.begin(b.SHA)
	}
	for range 30 {
		s.ci(c.SHA, func(b Build) []string {
			if slices.ContainsFunc(b.Chain, func(m Member) bool { return m.Number == 1 }) && ran(b, "linux") {
				return []string{"linux "}
			}
			return nil
		})
		s.tick()
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[2] [1]" {
		t.Errorf("landed %v and ejected %v, where #2 lands and #1 leaves", landed, ejected)
	}
	if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
		t.Errorf("the queue still holds %d pull requests and %d builds", len(s.w.PRs), len(s.w.Builds))
	}
}

// #1 of three breaks linux, and the candidate fails on linux and on mac, a flake. The first
// round's probes run both, and mac, retried, passes while they run, so the candidate's list is
// linux alone. They say nothing: the tick that reads the shorter list pushes a round over the
// same prefixes on linux. #1 leaves, #2 and #3 land, and the queue is empty.
func TestAListThatShrinksIsJudgedOnWhatItHoldsNow(t *testing.T) {
	s := newTicks(t, 1, 2, 3)
	s.tick()
	c := s.candidate(1, 2, 3)
	s.fail(c.SHA, "linux", "mac")
	jobs := []string{"linux", "mac"}
	first := pushedRound(s.tick(), c.SHA, jobs...)
	s.fail(c.SHA, "linux")
	shrunk := pushedRound(s.tick(), c.SHA, jobs...)
	if want := "[1:linux,mac 2:linux,mac 0:linux,mac] [1:linux 2:linux 0:linux]"; fmt.Sprint(first, shrunk) != want {
		t.Errorf("the first round and the tick that read the shorter list pushed %v %v, want %s", first, shrunk, want)
	}
	for range 40 {
		s.ci(c.SHA, breaks(1, "linux"))
		s.tick()
	}
	if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[2 3] [1]" {
		t.Errorf("landed %v and ejected %v, where #2 and #3 land and #1 leaves", landed, ejected)
	}
	if len(s.w.PRs) > 0 || len(s.w.Builds) > 0 {
		t.Errorf("the queue still holds %d pull requests and %d builds", len(s.w.PRs), len(s.w.Builds))
	}
	if bad := s.differ(jobs...); len(bad) > 0 {
		t.Errorf("ejected on %v, whose builds ran different jobs", bad)
	}
}

// #1's candidate failed on linux. Round 1's probe of #1 and round 3's ran linux and mac and
// failed, and round 2's of the trunk alone ran linux and passed. Read on linux they would be
// #1's fair test, but its failures ran another list than its pass. Nobody leaves, and the
// round pushed probes #1 again on linux.
func TestNoFairTestHoldsBuildsAskedToRunDifferentLists(t *testing.T) {
	var now time.Time
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	one, linux, both := []Member{member(1, "m1")}, []string{"linux"}, []string{"linux", "mac"}
	w := World{Now: at(10), Trunk: "trunk", Repo: commits{}, PRs: queuedAt(now, 1), Builds: []Build{
		{SHA: "m1", Base: "trunk", Chain: one, Verdict: Failure, Failed: linux, Pushed: now, Started: now},
		{SHA: "p1", Kind: Probe, Base: "trunk", Chain: one, Round: 1, Of: "m1", Verdict: Failure, Failed: linux, Runs: both, Pushed: at(1), Started: at(1)},
		{SHA: "p2", Kind: Probe, Base: "trunk", Round: 2, Of: "m1", Verdict: Success, Runs: linux, Pushed: at(2), Started: at(2)},
		{SHA: "p3", Kind: Probe, Base: "trunk", Chain: one, Round: 3, Of: "m1", Verdict: Failure, Failed: linux, Runs: both, Pushed: at(3), Started: at(3)},
	}}
	acts := Plan(w, probing)
	if ejected, evidence := ejections(acts); len(ejected) > 0 {
		t.Errorf("ejected %v on %v, whose failures ran linux and mac and whose pass ran linux", ejected, evidence)
	}
	var pushed []string
	for _, b := range evidence(acts) {
		pushed = append(pushed, fmt.Sprintf("round %d of %d on %v", b.Round, len(b.Chain), b.Runs))
	}
	if want := "[round 4 of 1 on [linux]]"; fmt.Sprint(pushed) != want {
		t.Errorf("pushed %v, want %s", pushed, want)
	}
}

// #1's candidate failed on linux, and so did round 1's probe of #1; by the tick that reads it
// the candidate has failed on mac too. That failure counts for nothing: the round the tick
// pushes probes #1 again, on both, not the trunk alone.
func TestAFailureThatRanFewerJobsCountsForNothing(t *testing.T) {
	s := newTicks(t, 1)
	s.tick()
	c := s.candidate(1)
	s.fail(c.SHA, "linux")
	jobs := []string{"linux", "mac"}
	one := s.tick()
	s.fail(evidence(one)[0].SHA, "linux")
	s.fail(c.SHA, "linux", "mac")
	if pushed := fmt.Sprint(pushedRound(one, c.SHA, jobs...), pushedRound(s.tick(), c.SHA, jobs...)); pushed != "[1:linux] [1:linux,mac]" {
		t.Errorf("rounds 1 and 2 pushed %s, want [1:linux] [1:linux,mac]", pushed)
	}
}

// The candidate of #1 failed with no context named, and round 1 probes #1 asked to run none;
// by the tick that reads it the candidate has failed on linux, so the probe, still running,
// says nothing, and the round that tick pushes probes #1 again on linux. The same holds the
// other way: a probe pushed on linux says nothing once the candidate names no context.
func TestAProbeCountsOnlyForTheListItWasPushedOn(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after []string
		want          string
	}{
		{"none then linux", nil, []string{"linux"}, "[1:] [1:linux]"},
		{"linux then none", []string{"linux"}, nil, "[1:linux] [1:]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTicks(t, 1)
			s.tick()
			c := s.candidate(1)
			s.fail(c.SHA, tc.before...)
			first := pushedRound(s.tick(), c.SHA, "linux")
			s.fail(c.SHA, tc.after...)
			if pushed := fmt.Sprint(first, pushedRound(s.tick(), c.SHA, "linux")); pushed != tc.want {
				t.Errorf("rounds 1 and 2 pushed %s, want %s", pushed, tc.want)
			}
		})
	}
}

// #1 breaks linux, and its candidate failed on linux. Round 1 probes #1 on linux, and probes
// are turned off while it runs. Where the candidate has since failed on mac too, the probe says
// nothing, and the next round builds #1's tree whole; where its list is still linux, the probe
// counts, and the next round, its test's pass, builds the trunk alone whole. Either way the
// rounds go on as whole builds, and #1 leaves.
func TestAProbeInFlightWhenProbesTurnOffCountsOnlyForItsList(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failed []string
		want   string
	}{
		{"the list grew", []string{"linux", "mac"}, "[1:whole]"},
		{"the list stands", []string{"linux"}, "[0:whole]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTicks(t, 1)
			s.tick()
			c := s.candidate(1)
			s.fail(c.SHA, "linux")
			first := pushedRound(s.tick(), c.SHA, "linux")
			s.c.Probes = false
			s.fail(c.SHA, tc.failed...)
			if pushed := fmt.Sprint(first, pushedRound(s.tick(), c.SHA, "linux")); pushed != "[1:linux] "+tc.want {
				t.Errorf("rounds 1 and 2 pushed %s, want [1:linux] %s", pushed, tc.want)
			}
			for range 20 {
				s.ci(c.SHA, breaks(1, "linux"))
				s.tick()
			}
			for _, b := range s.pushed() {
				if b.Round > 1 && b.Kind != Check {
					t.Errorf("round %d pushed a build of kind %d, where probes are off", b.Round, b.Kind)
				}
			}
			if landed, ejected := s.outcome(); fmt.Sprint(landed, ejected) != "[] [1]" {
				t.Errorf("landed %v and ejected %v, where #1 leaves", landed, ejected)
			}
		})
	}
}
