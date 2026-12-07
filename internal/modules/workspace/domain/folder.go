package domain

type Folder struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Visibility  string `json:"visibility"`
	Color       string `json:"color"`
	CreatedBy   string `json:"createdBy"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

type FolderImpact struct {
	CanvasCount  int    `json:"canvasCount"`
	TrashCount   int    `json:"trashCount"`
	BlockedCount int    `json:"blockedCount"`
	Review       string `json:"review"`
}
