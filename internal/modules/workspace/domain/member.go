package domain

type Member struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	UserID      string `json:"userId"`
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

type Invite struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspaceId"`
	WorkspaceName   string `json:"workspaceName"`
	Email           string `json:"email"`
	EmailNormalized string `json:"emailNormalized"`
	Role            string `json:"role"`
	Status          string `json:"status"`
	InvitedBy       string `json:"invitedBy"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	ExpiresAt       int64  `json:"expiresAt"`
	OwnerID         string `json:"-"`
	RespondedBy     string `json:"-"`
	Expired         bool   `json:"-"`
}

func AssignableRole(role string) bool {
	return role == "admin" || role == "member"
}
