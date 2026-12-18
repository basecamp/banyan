package queue

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests reach each world by planning forward from an empty queue, minute by minute.
// Every action a plan gives is carried out as the runner carries it out, a landing checked
// with Verify first, and each build CI is given ends when its fate says, counted from its push.
// They run at one setting: three slots, batches of eight, a gather of two, probes, cancels.

// ledger is a git that remembers every commit the queue pushed, as a remote does, so a build
// begun again gets a commit of its own.
type ledger struct{ seen map[SHA]bool }

func (l ledger) Merge(parent SHA, pr PR, note string) (SHA, bool) {
	return commits{}.Merge(parent, pr, note)
}
func (l ledger) Mark(parent SHA, note string) SHA { return commits{}.Mark(parent, note) }
func (l ledger) Seen(sha SHA) bool                { return l.seen[sha] }

// fate is what CI does with a build, in minutes after its push: it begins at begin, where
// begin is not negative, and reports v at end, where end is not negative.
type fate struct {
	begin, end int
	v          Verdict
}

func ends(end int, v Verdict) fate { return fate{-1, end, v} }

var never = fate{-1, -1, Pending}

type story struct {
	t     *testing.T
	w     World
	c     Config
	git   ledger
	start time.Time
	// fate is the fate of a build, nth counting the builds of the same tree pushed before it.
	fate   func(b Build, nth int) fate
	due    map[SHA]fate
	nth    map[string]int
	arrive map[int]func()
	landed map[int]int
	out    map[int]int
	most   int
	mostAt int
}

func storyOf(t *testing.T, fates func(b Build, nth int) fate) *story {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	git := ledger{seen: map[SHA]bool{}}
	c := Config{Slots: 3, MaxBatch: 8, Gather: 2, Probes: true, Cancels: true, Timeout: 90 * time.Minute, Recheck: 10 * time.Minute}
	return &story{t: t, c: c, git: git, start: start, w: World{Now: start, Trunk: "trunk", Repo: git}, fate: fates,
		due: map[SHA]fate{}, nth: map[string]int{}, arrive: map[int]func(){}, landed: map[int]int{}, out: map[int]int{}}
}

func (s *story) minutes() int { return int(s.w.Now.Sub(s.start) / time.Minute) }

func (s *story) queue(first bool, numbers ...int) {
	for _, n := range numbers {
		s.w.PRs = append(s.w.PRs, PR{Number: n, Head: fmt.Sprintf("h%d", n), Queued: s.w.Now.Add(time.Duration(n) * time.Second), Checks: Success, First: first})
	}
}

// at queues these pull requests at that minute.
func (s *story) at(minute int, first bool, numbers ...int) {
	s.arrive[minute] = func() { s.queue(first, numbers...) }
}

func chainNumbers(chain []Member) []int {
	ns := []int{}
	for _, m := range chain {
		ns = append(ns, m.Number)
	}
	return ns
}

func buildName(b Build) string {
	kind := map[Kind]string{Candidate: "candidate", Check: "check", Probe: "probe"}[b.Kind]
	if b.Round > 0 {
		return fmt.Sprintf("%s r%d of %.20s %v", kind, b.Round, b.Of, chainNumbers(b.Chain))
	}
	return fmt.Sprintf("%s %v", kind, chainNumbers(b.Chain))
}

func verdictName(v Verdict) string {
	return map[Verdict]string{Pending: "", Success: " (passed)", Failure: " (failed)", Error: " (errored)"}[v]
}

func (s *story) describe(acts []Action) string {
	var said []string
	for _, a := range acts {
		switch a.Do {
		case "push":
			said = append(said, "push "+buildName(a.Build))
		case "delete":
			name := a.SHA
			for _, b := range s.w.Builds {
				if b.SHA == a.SHA {
					name = buildName(b) + verdictName(b.Verdict)
				}
			}
			said = append(said, "delete "+name)
		case "land":
			said = append(said, fmt.Sprintf("land %v", chainNumbers(a.Members)))
		case "eject":
			said = append(said, fmt.Sprintf("eject #%d", a.PR))
		case "note":
			said = append(said, fmt.Sprintf("note #%d %q", a.PR, a.Text))
		}
	}
	return strings.Join(said, "; ")
}

func (s *story) carry(acts []Action) {
	s.t.Helper()
	for _, a := range acts {
		switch a.Do {
		case "push":
			s.w.Builds = append(s.w.Builds, a.Build)
			s.git.seen[a.Build.SHA] = true
		case "delete":
			s.w.Builds = slices.DeleteFunc(s.w.Builds, func(b Build) bool { return b.SHA == a.SHA })
		case "eject":
			s.w.PRs = slices.DeleteFunc(s.w.PRs, func(pr PR) bool { return pr.Number == a.PR })
			s.out[a.PR] = s.minutes()
		case "note":
			for i := range s.w.PRs {
				if s.w.PRs[i].Number == a.PR {
					s.w.PRs[i].Note = a.Text
				}
			}
		case "land":
			if err := Verify(s.w, a); err != nil {
				s.t.Logf("      the runner skips land %v: %v", chainNumbers(a.Members), err)
				continue
			}
			s.w.Trunk = a.SHA
			for _, m := range a.Members {
				s.landed[m.Number] = s.minutes()
			}
			s.w.PRs = slices.DeleteFunc(s.w.PRs, func(pr PR) bool {
				return slices.ContainsFunc(a.Members, func(m Member) bool { return m.Number == pr.Number })
			})
			s.w.Builds = slices.DeleteFunc(s.w.Builds, func(b Build) bool { return b.SHA == a.SHA })
		}
	}
}

func (s *story) pendingCandidates() (n int) {
	for _, b := range s.w.Builds {
		if b.Kind == Candidate && b.Verdict == Pending {
			n++
		}
	}
	return n
}

// tick plans and carries out until a plan is empty, six plans at most, as the runner's work
// does at one clock, and counts the candidates in CI after each.
func (s *story) tick() {
	s.t.Helper()
	for range 6 {
		acts := Plan(s.w, s.c)
		if len(acts) == 0 {
			return
		}
		s.t.Logf("%3dm: %s", s.minutes(), s.describe(acts))
		s.carry(acts)
		if n := s.pendingCandidates(); n > s.most {
			s.most, s.mostAt = n, s.minutes()
		}
	}
}

func treeName(b Build) string {
	return fmt.Sprintf("%d r%d %v", b.Kind, b.Round, chainNumbers(b.Chain))
}

// report gives each build its verdict, or its start, where its fate says that minute has come.
func (s *story) report() {
	m := s.minutes()
	for i := range s.w.Builds {
		b := &s.w.Builds[i]
		d, ok := s.due[b.SHA]
		if !ok {
			pushed := int(b.Pushed.Sub(s.start) / time.Minute)
			d = s.fate(*b, s.nth[treeName(*b)])
			s.nth[treeName(*b)]++
			if d.begin >= 0 {
				d.begin += pushed
			}
			if d.end >= 0 {
				d.end += pushed
			}
			s.due[b.SHA] = d
		}
		if b.Verdict != Pending {
			continue
		}
		if d.begin >= 0 && m >= d.begin && b.Started.IsZero() {
			b.Started = s.w.Now
			s.t.Logf("%3dm:   CI begins %s", m, buildName(*b))
		}
		if d.end >= 0 && m >= d.end {
			b.Verdict = d.v
			if b.Started.IsZero() {
				b.Started = b.Pushed
			}
			s.t.Logf("%3dm:   CI says %s%s", m, buildName(*b), verdictName(b.Verdict))
		}
	}
}

// run goes minute by minute to until: verdicts first, then arrivals, then the tick.
func (s *story) run(until int) {
	s.t.Helper()
	for m := 0; m <= until; m++ {
		s.w.Now = s.start.Add(time.Duration(m) * time.Minute)
		s.report()
		if arrive := s.arrive[m]; arrive != nil {
			arrive()
		}
		s.tick()
	}
	s.t.Logf("landed %v, taken out %v, most candidates in CI %d at %dm", s.landed, s.out, s.most, s.mostAt)
}

func is(b Build, kind Kind, numbers ...int) bool {
	return b.Kind == kind && slices.Equal(chainNumbers(b.Chain), numbers)
}

func holds(b Build, n int) bool { return slices.Contains(chainNumbers(b.Chain), n) }

func (s *story) allLanded(numbers ...int) {
	s.t.Helper()
	for _, n := range numbers {
		if _, ok := s.landed[n]; !ok {
			s.t.Errorf("#%d never landed", n)
		}
	}
}

func (s *story) nobodyOut() {
	s.t.Helper()
	if len(s.out) > 0 {
		s.t.Errorf("taken out: %v, of %d pull requests none of which breaks the build", s.out, len(s.landed)+len(s.out)+len(s.w.PRs))
	}
}

// #1 is innocent and its own candidate fails. #2 and #3 are stacked on it. #1's rounds go
// fail, pass, fail, and on the tick its third fails, the candidate stacked on it passes: it
// lands #1 with #2 and #3. A candidate of #2 to #5 built beside the red passes a minute before
// that tick, on it, or a minute after. All five land and nobody is taken out.
func TestAnInnocentRedKeepsTheRescueOfItsStackWhenACandidateBesideItPasses(t *testing.T) {
	for _, order := range []struct {
		name  string
		shift int
	}{{"a minute before the stack", -1}, {"with the stack", 0}, {"a minute after the stack", 1}} {
		shift := order.shift
		t.Run(order.name, func(t *testing.T) {
			s := storyOf(t, func(b Build, nth int) fate {
				switch {
				case is(b, Candidate, 1):
					return ends(10, Failure)
				case is(b, Candidate, 1, 2, 3):
					return ends(20, Success)
				case is(b, Candidate, 2, 3, 4, 5):
					return ends(12+shift, Success)
				case is(b, Probe, 1):
					return ends(4, Failure)
				case b.Kind == Probe:
					return ends(4, Success)
				}
				return ends(10, Success)
			})
			s.at(0, false, 1)
			s.at(2, false, 2, 3)
			s.at(10, false, 4, 5)
			s.run(60)
			s.nobodyOut()
			s.allLanded(1, 2, 3, 4, 5)
		})
	}
}

// #1 and #2 fail together once, a flake that never repeats, while #1 to #4 build stacked on
// them and will pass. #3 and #4, built beside the red, hit a flaky job that fails again on
// every probe that holds #3. None of the four breaks the build: all four land and nobody is
// taken out.
func TestAFlakeThatRepeatsBesideARedTakesNobodyOut(t *testing.T) {
	s := storyOf(t, func(b Build, nth int) fate {
		switch {
		case is(b, Candidate, 1, 2):
			return ends(12, Failure)
		case is(b, Candidate, 1, 2, 3, 4):
			return ends(34, Success)
		case is(b, Candidate, 3, 4):
			return ends(10, Failure)
		case b.Kind == Probe && holds(b, 3):
			return ends(4, Failure)
		case is(b, Probe):
			return fate{1, 4, Success}
		case b.Kind == Probe:
			return ends(4, Success)
		}
		return ends(30, Success)
	})
	s.at(0, false, 1, 2)
	s.at(2, false, 3, 4)
	s.run(120)
	s.nobodyOut()
	s.allLanded(1, 2, 3, 4)
}

// #1 fails with #1 to #3 and #1 to #5 stacked on it, and #2 to #5 are built beside it. That
// build is lost two minutes later, #6 and #7 join, and the freed slot takes #2 to #7. When #2
// to #5 are due to be built again, every slot is taken: the queue never has more candidates in
// CI than its three slots.
func TestACandidateBuiltAgainBesideARedNeverRunsPastTheSlots(t *testing.T) {
	s := storyOf(t, func(b Build, nth int) fate {
		switch {
		case is(b, Candidate, 1):
			return ends(10, Failure)
		case is(b, Candidate, 2, 3, 4, 5) && nth == 0:
			return ends(2, Error)
		}
		return never
	})
	s.at(0, false, 1)
	s.at(2, false, 2, 3)
	s.at(4, false, 4, 5)
	s.at(12, false, 6, 7)
	s.run(30)
	if s.most > s.c.Slots {
		t.Errorf("%d candidates in CI at %dm, with %d slots", s.most, s.mostAt, s.c.Slots)
	}
}

// #3 breaks the build and #1, #2, #4 and #5 do not. #1 to #3 fail with #1 to #5 stacked on
// them, and the rounds clear #1 and #2 and put #3 to its fair test, which ends at 20m. Beside
// the red, #4 and #5 build, then #1 and #2 on them, and both pass at 18m. With more arrivals,
// the same happens again to the next red that holds #3. #3 is out when its first fair test
// ends, at 20m, and the others land.
func TestABreakerIsTakenOutWhenItsFirstFairTestEnds(t *testing.T) {
	for _, again := range []bool{false, true} {
		name := "one landing beside"
		if again {
			name = "two landings beside"
		}
		t.Run(name, func(t *testing.T) {
			s := storyOf(t, func(b Build, nth int) fate {
				v := Success
				if holds(b, 3) {
					v = Failure
				}
				if b.Kind == Probe {
					if holds(b, 3) && b.Round >= 3 {
						return ends(4, v)
					}
					return ends(2, v)
				}
				switch {
				case is(b, Candidate, 1, 2, 3, 4, 5), is(b, Candidate, 6, 7, 3, 8, 9):
					return ends(20, v)
				case is(b, Candidate, 4, 5), is(b, Candidate, 8, 9):
					return ends(8, v)
				case is(b, Candidate, 4, 5, 1, 2), is(b, Candidate, 8, 9, 6, 7):
					return ends(6, v)
				}
				return ends(10, v)
			})
			s.at(0, false, 1, 2, 3)
			s.at(2, false, 4, 5)
			good := []int{1, 2, 4, 5}
			if again {
				s.at(18, true, 6, 7)
				s.at(20, false, 8, 9)
				good = append(good, 6, 7, 8, 9)
			}
			s.run(150)
			if at, ok := s.out[3]; !ok || at != 20 {
				t.Errorf("#3 is taken out at %dm (out: %v), not at 20m when its first fair test ends", at, ok)
			}
			if others := slices.Collect(maps.Keys(s.out)); len(others) > 1 || (len(others) == 1 && others[0] != 3) {
				t.Errorf("taken out: %v", s.out)
			}
			s.allLanded(good...)
		})
	}
}
