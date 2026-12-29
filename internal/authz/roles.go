// Package authz defines tenant-scoped authorization roles and actions.
package authz

import (
	"errors"
	"strings"

	"github.com/qianhh/ai-gateway/internal/chat"
)

// Action identifies a control-plane or data-plane operation.
type Action string

const (
	// ActionManageTenant identifies tenant configuration changes.
	ActionManageTenant Action = "tenant.manage"
	// ActionManageKeys identifies API key lifecycle operations.
	ActionManageKeys Action = "key.manage"
	// ActionManageModels identifies model configuration operations.
	ActionManageModels Action = "model.manage"
	// ActionReadUsage identifies usage reads.
	ActionReadUsage Action = "usage.read"
	// ActionInvokeModel identifies a data-plane model invocation.
	ActionInvokeModel Action = "model.invoke"
)

var (
	// ErrPermissionDenied indicates that the principal lacks the requested action.
	ErrPermissionDenied = errors.New("permission denied")
	// ErrModelUnavailable conceals missing, cross-tenant, and out-of-scope models.
	ErrModelUnavailable = errors.New("model not found")
)

// AdminPrincipal identifies an administrator authenticated outside the data plane.
type AdminPrincipal struct {
	// Subject is the stable identity of the administrator.
	Subject string `json:"subject"`
	// TenantID is the tenant boundary for all operations by this administrator.
	TenantID string `json:"tenant_id"`
	// Roles lists the administrator's tenant-scoped roles.
	Roles []chat.Role `json:"roles"`
}

// Authorize checks whether one of the principal's roles grants the requested action.
func Authorize(roles []chat.Role, action Action) error {
	for _, role := range roles {
		if role == chat.RoleTenantAdmin {
			return nil
		}
		switch action {
		case ActionManageKeys:
			if role == chat.RoleKeyManager {
				return nil
			}
		case ActionManageModels, ActionInvokeModel:
			if role == chat.RoleModelOperator {
				return nil
			}
		case ActionReadUsage:
			if role == chat.RoleUsageReader {
				return nil
			}
		}
	}
	return ErrPermissionDenied
}

// AuthorizeModelCall checks role and key scope before a model can be invoked.
func AuthorizeModelCall(principal chat.Principal, modelID string) error {
	if strings.TrimSpace(principal.TenantID) == "" || strings.TrimSpace(principal.KeyID) == "" || Authorize(principal.Roles, ActionInvokeModel) != nil {
		return ErrPermissionDenied
	}
	for _, scopedID := range principal.ModelScopes {
		if strings.TrimSpace(scopedID) == modelID && modelID != "" {
			return nil
		}
	}
	return ErrModelUnavailable
}
