package realtime

import "time"

// 帧负载约定：snapshot 是全量替换（缺省字段视为空），event 是局部更新
// （缺省字段表示该部分不变）。Seq 是事件级全局序号，客户端据此丢弃重复帧。

type ScoreRow struct {
	TeamID   int64  `json:"team_id"`
	TeamName string `json:"team_name"`
	Attack   int32  `json:"live_attack"`
	Total    int32  `json:"live_total"`
	Rank     int32  `json:"rank"`
}

type ScorePoint struct {
	RoundSeq int32 `json:"round_seq"`
	TeamID   int64 `json:"team_id"`
	Total    int32 `json:"cumulative_total"`
}

type Scoreboard struct {
	RoundSeq int32        `json:"round_seq"`
	Mode     string       `json:"mode"`
	Scores   []ScoreRow   `json:"scores"`
	History  []ScorePoint `json:"history,omitempty"`
}

type GameboxState struct {
	ID         int64  `json:"id"`
	TeamID     int64  `json:"team_id"`
	TeamName   string `json:"team_name"`
	TargetID   int64  `json:"target_id"`
	TargetName string `json:"target_name"`
	Status     string `json:"status"`
}

type CheckState struct {
	GameboxID int64     `json:"gamebox_id"`
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
}

type Gameboxes struct {
	Gameboxes []GameboxState `json:"gameboxes,omitempty"`
	Checks    []CheckState   `json:"checks,omitempty"`
}

type Submission struct {
	ID                int64     `json:"id"`
	RoundSeq          int32     `json:"round_seq"`
	SubmitterTeamID   int64     `json:"submitter_team_id"`
	SubmitterTeamName string    `json:"submitter_team_name"`
	VictimTeamName    string    `json:"victim_team_name"`
	TargetName        string    `json:"target_name"`
	Points            int32     `json:"points"`
	CreatedAt         time.Time `json:"created_at"`
}

type Submissions struct {
	Submissions []Submission `json:"submissions,omitempty"`
}

type Bulletin struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	Severity    string    `json:"severity"`
	PublishedAt time.Time `json:"published_at"`
}

type Bulletins struct {
	Bulletins []Bulletin `json:"bulletins,omitempty"`
	DeletedID int64      `json:"deleted_id,omitempty"`
}

type RoundInfo struct {
	ID        int64      `json:"id"`
	Seq       int32      `json:"seq"`
	Status    string     `json:"status"`
	StartedAt *time.Time `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	PausedAt  *time.Time `json:"paused_at"`
}

type Round struct {
	EventStatus string     `json:"event_status"`
	Round       *RoundInfo `json:"round"`
}
