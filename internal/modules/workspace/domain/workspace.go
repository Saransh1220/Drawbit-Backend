package domain

type Workspace struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	OwnerID         string `json:"ownerId"`
	Description     string `json:"description,omitempty"`
	Color           string `json:"color"`
	Role            string `json:"role"`
	CanEditCanvases bool   `json:"canEditCanvases"`
	MemberCount     int    `json:"memberCount"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}
