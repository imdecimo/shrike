// Package scoring settles round scores: attack, defense, adjustments,
// cumulative totals and ranks.
package scoring

import (
	"sort"
	"time"
)

// Team is a competing team.
type Team struct {
	ID        int64
	Name      string
	CreatedAt time.Time
}

// Target is a challenge target and the points it awards.
// DefensePointsSet distinguishes an explicit 0 from an unset value that
// should fall back to Input.DefensePoints.
type Target struct {
	ID               int64
	AttackPoints     int
	DefensePoints    int
	DefensePointsSet bool
}

// Gamebox is a running instance of a target owned by a team.
type Gamebox struct {
	ID       int64
	TeamID   int64
	TargetID int64
}

// Check is the health check outcome for a gamebox.
type Check struct {
	GameboxID int64
	Status    string
	CheckedAt time.Time
}

// Submission is a valid flag capture: one team's submission against
// another team's gamebox.
type Submission struct {
	ID              int64
	SubmitterTeamID int64
	VictimGameboxID int64
	VictimTargetID  int64
	SubmittedAt     time.Time
}

// Adjustment is a manual score change for a team.
type Adjustment struct {
	TeamID int64
	Points int
}

// Input is one round's settlement inputs. Adjustments and Previous are
// keyed by team ID.
type Input struct {
	Teams         []Team
	Targets       map[int64]Target
	Gameboxes     []Gamebox
	Checks        map[int64]Check
	Submissions   []Submission
	Adjustments   map[int64]int
	Previous      map[int64]int
	AttackMode    string
	DefensePoints int
	DownPenalty   int
	RoundEndedAt  time.Time
}

// TeamScore is one team's settled result for the round.
type TeamScore struct {
	TeamID      int64     `json:"team_id"`
	TeamName    string    `json:"team_name"`
	Attack      int       `json:"attack_points"`
	Defense     int       `json:"defense_points"`
	Adjustment  int       `json:"adjustment_points"`
	RoundTotal  int       `json:"round_total"`
	Cumulative  int       `json:"cumulative_total"`
	LastScoreAt time.Time `json:"last_score_at"`
	Rank        int       `json:"rank"`
}

// Result is a settled round. Teams keeps the input team order; Rank carries
// the standings position.
type Result struct {
	Teams            []TeamScore
	SubmissionPoints map[int64]int
}

// Settle computes round scores from check results and submissions. It is
// pure: it touches no database or network state.
func Settle(in Input) Result {
	scores := make(map[int64]*TeamScore, len(in.Teams))
	created := make(map[int64]time.Time, len(in.Teams))
	for _, team := range in.Teams {
		ts := &TeamScore{TeamID: team.ID, TeamName: team.Name, Cumulative: in.Previous[team.ID]}
		scores[team.ID] = ts
		created[team.ID] = team.CreatedAt
	}

	for _, gb := range in.Gameboxes {
		ts := scores[gb.TeamID]
		if ts == nil {
			continue
		}
		target := in.Targets[gb.TargetID]
		check, ok := in.Checks[gb.ID]
		if ok && check.Status == "ok" {
			pts := in.DefensePoints
			if target.DefensePointsSet {
				pts = target.DefensePoints
			}
			ts.Defense += pts
			ts.touch(check.CheckedAt)
		} else {
			if in.DownPenalty > 0 {
				ts.Defense -= in.DownPenalty
			}
			ts.touch(in.RoundEndedAt)
		}
	}

	submissionPoints := make(map[int64]int, len(in.Submissions))
	if in.AttackMode == "split" {
		groups := map[int64][]Submission{}
		for _, sub := range in.Submissions {
			groups[sub.VictimGameboxID] = append(groups[sub.VictimGameboxID], sub)
		}
		for _, subs := range groups {
			sort.Slice(subs, func(i, j int) bool {
				if !subs[i].SubmittedAt.Equal(subs[j].SubmittedAt) {
					return subs[i].SubmittedAt.Before(subs[j].SubmittedAt)
				}
				return subs[i].ID < subs[j].ID
			})
			target := in.Targets[subs[0].VictimTargetID]
			unique := map[int64]bool{}
			for _, sub := range subs {
				unique[sub.SubmitterTeamID] = true
			}
			n := len(unique)
			if n == 0 {
				continue
			}
			share := target.AttackPoints / n
			remainder := target.AttackPoints % n
			seen := map[int64]bool{}
			for i, sub := range subs {
				if seen[sub.SubmitterTeamID] {
					continue
				}
				seen[sub.SubmitterTeamID] = true
				pts := share
				if i == 0 {
					pts += remainder
				}
				submissionPoints[sub.ID] = pts
				if ts := scores[sub.SubmitterTeamID]; ts != nil {
					ts.Attack += pts
					ts.touch(sub.SubmittedAt)
				}
			}
		}
	} else {
		for _, sub := range in.Submissions {
			target := in.Targets[sub.VictimTargetID]
			submissionPoints[sub.ID] = target.AttackPoints
			if ts := scores[sub.SubmitterTeamID]; ts != nil {
				ts.Attack += target.AttackPoints
				ts.touch(sub.SubmittedAt)
			}
		}
	}

	for teamID, pts := range in.Adjustments {
		if ts := scores[teamID]; ts != nil {
			ts.Adjustment += pts
			ts.touch(in.RoundEndedAt)
		}
	}

	out := make([]TeamScore, 0, len(in.Teams))
	for _, team := range in.Teams {
		ts := scores[team.ID]
		ts.RoundTotal = ts.Attack + ts.Defense + ts.Adjustment
		ts.Cumulative += ts.RoundTotal
		if ts.LastScoreAt.IsZero() {
			ts.LastScoreAt = in.RoundEndedAt
		}
		out = append(out, *ts)
	}

	ranks := make(map[int64]int, len(out))
	ranked := make([]TeamScore, len(out))
	copy(ranked, out)
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.Cumulative != b.Cumulative {
			return a.Cumulative > b.Cumulative
		}
		if !a.LastScoreAt.Equal(b.LastScoreAt) {
			return a.LastScoreAt.Before(b.LastScoreAt)
		}
		if !created[a.TeamID].Equal(created[b.TeamID]) {
			return created[a.TeamID].Before(created[b.TeamID])
		}
		return a.TeamID < b.TeamID
	})
	for i, ts := range ranked {
		ranks[ts.TeamID] = i + 1
	}
	for i := range out {
		out[i].Rank = ranks[out[i].TeamID]
	}
	return Result{Teams: out, SubmissionPoints: submissionPoints}
}

func (s *TeamScore) touch(at time.Time) {
	if at.After(s.LastScoreAt) {
		s.LastScoreAt = at
	}
}
