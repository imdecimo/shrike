package scoring

import (
	"testing"
	"time"
)

func baseInput() Input {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return Input{
		Teams: []Team{
			{ID: 1, Name: "Blue", CreatedAt: t0},
			{ID: 2, Name: "Red", CreatedAt: t0.Add(time.Second)},
		},
		Targets: map[int64]Target{
			10: {ID: 10, AttackPoints: 50, DefensePoints: 30, DefensePointsSet: true},
		},
		Gameboxes: []Gamebox{
			{ID: 100, TeamID: 1, TargetID: 10},
			{ID: 200, TeamID: 2, TargetID: 10},
		},
		Checks: map[int64]Check{
			100: {GameboxID: 100, Status: "ok", CheckedAt: t0},
			200: {GameboxID: 200, Status: "down", CheckedAt: t0},
		},
		AttackMode:   "fixed",
		RoundEndedAt: t0.Add(5 * time.Minute),
	}
}

func TestSettleFixedWithDefenseAndDownPenalty(t *testing.T) {
	in := baseInput()
	in.DownPenalty = 5
	in.Submissions = []Submission{
		{ID: 1, SubmitterTeamID: 2, VictimGameboxID: 100, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-time.Minute)},
	}
	res := Settle(in)
	blue := res.Teams[0]
	red := res.Teams[1]
	if blue.Defense != 30 || blue.Attack != 0 || blue.RoundTotal != 30 {
		t.Fatalf("blue = %+v", blue)
	}
	if red.Defense != -5 || red.Attack != 50 || red.RoundTotal != 45 {
		t.Fatalf("red = %+v", red)
	}
	if blue.Rank != 2 || red.Rank != 1 {
		t.Fatalf("ranks = %d/%d", blue.Rank, red.Rank)
	}
}

func TestSettleSplitFloorAndRemainder(t *testing.T) {
	in := baseInput()
	in.AttackMode = "split"
	in.Targets[10] = Target{ID: 10, AttackPoints: 50, DefensePoints: 0, DefensePointsSet: true}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt}
	in.Submissions = []Submission{
		{ID: 1, SubmitterTeamID: 1, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-3 * time.Second)},
		{ID: 2, SubmitterTeamID: 2, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-2 * time.Second)},
		{ID: 3, SubmitterTeamID: 3, VictimGameboxID: 200, VictimTargetID: 10, SubmittedAt: in.RoundEndedAt.Add(-time.Second)},
	}
	in.Teams = append(in.Teams, Team{ID: 3, Name: "Green", CreatedAt: in.RoundEndedAt})
	res := Settle(in)
	if res.SubmissionPoints[1] != 18 || res.SubmissionPoints[2] != 16 || res.SubmissionPoints[3] != 16 {
		t.Fatalf("split points = %+v", res.SubmissionPoints)
	}
	for _, tc := range []struct {
		teamID int64
		want   int
	}{{1, 18}, {2, 16}, {3, 16}} {
		if got := teamByID(res, tc.teamID).Attack; got != tc.want {
			t.Fatalf("team %d attack = %d, want %d (points %+v)", tc.teamID, got, tc.want, res.SubmissionPoints)
		}
	}
}

func teamByID(res Result, teamID int64) TeamScore {
	for _, team := range res.Teams {
		if team.TeamID == teamID {
			return team
		}
	}
	return TeamScore{}
}

func TestSettleAdjustmentsAndCumulative(t *testing.T) {
	in := baseInput()
	in.Previous = map[int64]int{1: 100, 2: 90}
	in.Adjustments = map[int64]int{1: -10, 2: 20}
	res := Settle(in)
	if res.Teams[0].Cumulative != 120 || res.Teams[1].Cumulative != 110 {
		t.Fatalf("cumulative = %+v", res.Teams)
	}
}

func TestSettleExplicitZeroTargetDefense(t *testing.T) {
	in := baseInput()
	in.DefensePoints = 30
	in.Targets[10] = Target{ID: 10, AttackPoints: 50, DefensePoints: 0, DefensePointsSet: true}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt}
	res := Settle(in)
	if got := teamByID(res, 1).Defense; got != 0 {
		t.Fatalf("explicit zero target defense = %d, want 0", got)
	}
}

func TestSettleUnsetTargetDefenseFallsBackToInput(t *testing.T) {
	in := baseInput()
	in.DefensePoints = 25
	in.Targets[10] = Target{ID: 10, AttackPoints: 50}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt}
	res := Settle(in)
	if got := teamByID(res, 1).Defense; got != 25 {
		t.Fatalf("fallback defense = %d, want 25", got)
	}
}

func TestSettleRankTieUsesLastScoreThenCreatedAt(t *testing.T) {
	in := baseInput()
	in.Targets[10] = Target{ID: 10, AttackPoints: 0, DefensePoints: 10, DefensePointsSet: true}
	in.Checks[100] = Check{GameboxID: 100, Status: "ok", CheckedAt: in.RoundEndedAt.Add(-2 * time.Second)}
	in.Checks[200] = Check{GameboxID: 200, Status: "ok", CheckedAt: in.RoundEndedAt.Add(-time.Second)}
	res := Settle(in)
	// Same cumulative, Blue scored earlier -> rank 1.
	if res.Teams[0].Rank != 1 || res.Teams[1].Rank != 2 {
		t.Fatalf("ranks = %+v", res.Teams)
	}
}
