// Package queue plans a merge queue's next actions from the world it reads.
//
// Plan is a pure function: the world in, actions out. Nothing is stored between ticks, so
// the same world always gives the same actions, and a recorded world replays exactly.
package queue

import (
	"strconv"
	"time"
)

// SHA names a commit.
type SHA = string

// Verdict is what CI said of a commit.
type Verdict int

const (
	Pending Verdict = iota
	Success
	Failure
	// Error is a build that ended with no verdict on the code: cancelled, lost, timed out.
	Error
)

// Kind says what a build is for.
type Kind int

const (
	// Candidate is a whole build of a commit the trunk may fast-forward to.
	Candidate Kind = iota
	// Check is a whole build of a tree that never lands: evidence about the trunk's tip, or
	// about a prefix of a red candidate.
	Check
	// Probe reruns only what failed in a red candidate, on one prefix of it.
	Probe
)

// PR is a pull request labelled for the queue.
type PR struct {
	Number int
	Head   SHA
	// Branch is the head branch as GitHub's own merge commits name it, owner/branch.
	Branch string
	// Message is its title and description, where its merge says them rather than GitHub's
	// first line.
	Message string
	Queued  time.Time
	First   bool
	// Wait is why the pull request is not ready to join the chain, empty when it is: a hold
	// label, a draft, a base that is not the trunk, a review thread left open.
	Wait string
	// Unmergeable says git could not merge its head this pass, for a reason that is not a
	// conflict. It waits as the queue's own wait, not as a hold of its own.
	Unmergeable bool `json:",omitzero"`
	Checks      Verdict
	// Gate names the check that keeps it out, where the repository's are named.
	Gate string
	// Note is the description of the queue's status on its head, as last written.
	Note string
}

// Member is one pull request merged into a chain: the head merged, and the merge commit that
// has no attempt number, which names this prefix of the chain whatever attempt built it.
type Member struct {
	Number int
	Head   SHA
	Merge  SHA
}

// Build is a commit the queue pushed for CI, read back from its branch and statuses.
type Build struct {
	SHA  SHA
	Kind Kind
	// Landed is when the queue marked this candidate landed, zero until it has.
	Landed time.Time `json:",omitzero"`
	// Base is the trunk commit the chain stands on, and Chain the prefix this build tests.
	Base  SHA
	Chain []Member
	// Round is the blame round a build belongs to, 0 for a candidate stacked on the chain.
	Round int
	// Of names the red candidate a round's build is evidence about, by its prefix.
	Of      SHA
	Verdict Verdict
	// Failed names the contexts that failed on the commit beside its verdict's own: the jobs
	// of its build, where the repository's CI reports each as a context.
	Failed []string
	// Passed names the contexts that read success on the commit beside its verdict's own, as
	// the tick read them. A check run that was skipped reads success too, and a later run of
	// the same name can add one or take it back out.
	Passed []string `json:",omitzero"`
	// Pushed is the time of the queue's latest status on this commit.
	Pushed time.Time
	// Started is when CI began running the build: zero until it has, and always zero where
	// the repository's CI does not say.
	Started time.Time
	// late marks a build read as lost for outliving the timeout with no verdict of its own.
	late bool
}

// Tests is the prefix whose tree this build has.
func (b Build) Tests() SHA {
	if len(b.Chain) == 0 {
		return b.Base
	}
	return b.Chain[len(b.Chain)-1].Merge
}

// begun says CI has begun running the build: it says so, or it has reported on it.
func (b Build) begun() bool { return !b.Started.IsZero() || b.Verdict != Pending }

// above is the part of the build's chain above the trunk, and whether the trunk is on it.
func (b Build) above(trunk SHA) ([]Member, bool) {
	if b.Base == trunk {
		return b.Chain, true
	}
	for i, m := range b.Chain {
		if m.Merge == trunk {
			return b.Chain[i+1:], true
		}
	}
	return nil, false
}

// Repo is the git the planner builds commits with. Each answer depends on its arguments
// alone, so the same queue always gives the same SHAs.
type Repo interface {
	// Merge is the commit that merges the pull request's head onto parent, carrying note,
	// or false when they conflict. Where git cannot make the merge at all, it panics with
	// Unmerged.
	Merge(parent SHA, pr PR, note string) (SHA, bool)
	// Mark is an empty commit on parent that carries note.
	Mark(parent SHA, note string) SHA
	// Seen says whether the queue ever pushed this commit for CI.
	Seen(SHA) bool
}

// Unmerged is a merge of the pull request's head that git could not make, for a reason that is
// not a conflict. It reads as git's error.
type Unmerged struct {
	Number int
	Head   SHA
	Err    error
}

func (u Unmerged) Error() string { return u.Err.Error() }
func (u Unmerged) Unwrap() error { return u.Err }

// UnmergeableWait is why a pull request git could not merge waits.
const UnmergeableWait = "git could not merge it"

// MoreThreadsWait, HeldWait and ThreadsWait are the waits a pull request's own people set: more
// review threads than the queue reads, a hold label, and review threads left unresolved.
const MoreThreadsWait = "it has more review threads than the queue reads"

func HeldWait(label string) string { return "it is labelled " + label }

func ThreadsWait(unresolved int) string {
	return strconv.Itoa(unresolved) + " review threads are unresolved"
}

// World is everything a tick reads.
type World struct {
	Now    time.Time
	Trunk  SHA
	PRs    []PR
	Builds []Build
	Repo   Repo `json:"-"`
}

// Config holds the dials.
type Config struct {
	// Slots is how many candidates the queue keeps under test at once.
	Slots int
	// MaxBatch is how many pull requests one candidate adds to the chain.
	MaxBatch int
	// Gather is how many pull requests a candidate must add to be built while another is
	// still building. With none building, a candidate takes whatever is ready.
	Gather int
	// Probes says the repository's CI answers a probe commit by running only what failed.
	Probes bool
	// Cancels says the repository's CI stops a build whose branch is deleted. Where it does
	// not, a build the queue no longer wants holds its slot until it reports.
	Cancels bool
	// Timeout is how long a build may go without a verdict before it is built again.
	Timeout time.Duration
	// Recheck is the wait before a red trunk, or a CI that errored, is tried again.
	Recheck time.Duration
	// Keep is how long a candidate's branch stands after the queue marks it landed.
	Keep time.Duration `json:",omitzero"`
}

// Action is one thing a tick does. The executor applies them in order.
type Action struct {
	// Do is push, land, delete, eject or note.
	Do    string `json:"do"`
	Build Build  `json:"build,omitzero"`  // push
	SHA   SHA    `json:"sha,omitempty"`   // land, delete
	PR    int    `json:"pr,omitempty"`    // eject, note
	Cause string `json:"cause,omitempty"` // eject: culprit, and in recordings from before v0.4, conflict
	Text  string `json:"text,omitempty"`
	// Evidence is the builds an ejection rests on, and Members the pull requests a landing lands.
	Evidence []SHA    `json:"evidence,omitempty"`
	Members  []Member `json:"members,omitempty"`
}
