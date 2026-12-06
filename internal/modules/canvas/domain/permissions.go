package domain

import auth "github.com/drawbit/backend/internal/modules/auth/domain"

func CanUsePersonalCloud(user *auth.User) bool {
	return user != nil && !user.IsAnonymous && user.HasActivePlus()
}

func CanAccessPersonal(ownerID string, canvas Drawing) bool {
	return canvas.DeletedAt == nil && OwnsPersonal(ownerID, canvas)
}

func OwnsPersonal(ownerID string, canvas Drawing) bool {
	return ownerID != "" && canvas.OwnerID == ownerID && canvas.WorkspaceID == nil &&
		canvas.FolderID == nil &&
		canvas.Visibility == "private" && canvas.EncryptionMode == "rest"
}
