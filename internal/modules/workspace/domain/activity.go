package domain

import "time"

type Activity struct {
	ID          string           `json:"id"`
	WorkspaceID string           `json:"workspaceId"`
	Type        string           `json:"type"`
	ActorID     string           `json:"actorUid"`
	ActorName   string           `json:"actorName"`
	TargetID    string           `json:"targetId"`
	TargetName  string           `json:"targetName"`
	TargetType  string           `json:"targetType"`
	DrawingID   *string          `json:"drawingId,omitempty"`
	CreatedAt   int64            `json:"createdAt"`
	Position    ActivityPosition `json:"-"`
}

type ActivityPosition struct {
	Time *time.Time
	ID   string
}
