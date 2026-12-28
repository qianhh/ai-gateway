package authz

import (
	"errors"
	"testing"

	"github.com/qianhh/ai-gateway/internal/chat"
)

func TestAuthorizeRoleActions(t *testing.T) {
	tests := []struct {
		role   chat.Role
		action Action
		allow  bool
	}{
		{chat.RoleTenantAdmin, ActionManageTenant, true},
		{chat.RoleTenantAdmin, ActionManageKeys, true},
		{chat.RoleTenantAdmin, ActionManageModels, true},
		{chat.RoleTenantAdmin, ActionReadUsage, true},
		{chat.RoleKeyManager, ActionManageKeys, true},
		{chat.RoleKeyManager, ActionManageModels, false},
		{chat.RoleModelOperator, ActionManageModels, true},
		{chat.RoleModelOperator, ActionInvokeModel, true},
		{chat.RoleModelOperator, ActionManageKeys, false},
		{chat.RoleUsageReader, ActionReadUsage, true},
		{chat.RoleUsageReader, ActionManageKeys, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.role)+"/"+string(tt.action), func(t *testing.T) {
			err := Authorize([]chat.Role{tt.role}, tt.action)
			if tt.allow && err != nil {
				t.Fatalf("Authorize() error = %v", err)
			}
			if !tt.allow && !errors.Is(err, ErrPermissionDenied) {
				t.Fatalf("Authorize() error = %v, want ErrPermissionDenied", err)
			}
		})
	}
}

func TestAuthorizeModelCallRequiresRoleAndNonEmptyScope(t *testing.T) {
	base := chat.Principal{TenantID: "tenant-a", KeyID: "key-a", Roles: []chat.Role{chat.RoleModelOperator}}
	tests := []struct {
		name    string
		modify  func(*chat.Principal)
		wantErr error
	}{
		{name: "allowed", modify: func(p *chat.Principal) { p.ModelScopes = []string{"model-a"} }},
		{name: "empty scope", wantErr: ErrModelUnavailable},
		{name: "outside scope", modify: func(p *chat.Principal) { p.ModelScopes = []string{"model-b"} }, wantErr: ErrModelUnavailable},
		{name: "wrong role", modify: func(p *chat.Principal) {
			p.ModelScopes = []string{"model-a"}
			p.Roles = []chat.Role{chat.RoleUsageReader}
		}, wantErr: ErrPermissionDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			principal := base
			principal.ModelScopes = append([]string(nil), base.ModelScopes...)
			principal.Roles = append([]chat.Role(nil), base.Roles...)
			if tt.modify != nil {
				tt.modify(&principal)
			}
			err := AuthorizeModelCall(principal, "model-a")
			if tt.wantErr == nil && err != nil {
				t.Fatalf("AuthorizeModelCall() error = %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("AuthorizeModelCall() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
