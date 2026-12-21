package types

import (
	"time"

	"gorm.io/gorm"
)

// OrgMemberRole represents the role of an organization member
type OrgMemberRole string

const (
	// OrgRoleAdmin has full control over the organization and shared knowledge bases
	OrgRoleAdmin OrgMemberRole = "admin"
	// OrgRoleEditor can edit shared knowledge base content but cannot manage settings
	OrgRoleEditor OrgMemberRole = "editor"
	// OrgRoleViewer can only view and search shared knowledge bases
	OrgRoleViewer OrgMemberRole = "viewer"
)

// IsValid checks if the role is valid
func (r OrgMemberRole) IsValid() bool {
	switch r {
	case OrgRoleAdmin, OrgRoleEditor, OrgRoleViewer:
		return true
	default:
		return false
	}
}

// HasPermission checks if this role has at least the required permission level
func (r OrgMemberRole) HasPermission(required OrgMemberRole) bool {
	roleLevel := map[OrgMemberRole]int{
		OrgRoleAdmin:  3,
		OrgRoleEditor: 2,
		OrgRoleViewer: 1,
	}
	return roleLevel[r] >= roleLevel[required]
}

// KnowledgeBaseShare represents a sharing record of a knowledge base to an organization
type KnowledgeBaseShare struct {
	// Unique identifier
	ID string `json:"id" gorm:"type:varchar(36);primaryKey"`
	// Knowledge base ID being shared
	KnowledgeBaseID string `json:"knowledge_base_id" gorm:"type:varchar(36);not null;index"`
	// Organization ID receiving the share
	OrganizationID string `json:"organization_id" gorm:"type:varchar(36);not null;index"`
	// User ID who shared the knowledge base
	SharedByUserID string `json:"shared_by_user_id" gorm:"type:varchar(36);not null"`
	// Original tenant ID of the knowledge base (for cross-tenant embedding model access)
	SourceTenantID uint64 `json:"source_tenant_id" gorm:"not null;index"`
	// Permission level (admin/editor/viewer)
	Permission OrgMemberRole `json:"permission" gorm:"type:varchar(32);not null;default:'viewer'"`
	// Creation time
	CreatedAt time.Time `json:"created_at"`
	// Last updated time
	UpdatedAt time.Time `json:"updated_at"`
	// Deletion time (soft delete)
	DeletedAt gorm.DeletedAt `json:"deleted_at" gorm:"index"`
}

// TableName returns the table name for GORM
func (KnowledgeBaseShare) TableName() string {
	return "kb_shares"
}

// SharedKnowledgeBaseInfo represents a shared knowledge base with additional sharing info
type SharedKnowledgeBaseInfo struct {
	KnowledgeBase  *KnowledgeBase `json:"knowledge_base"`
	ShareID        string         `json:"share_id"`
	OrganizationID string         `json:"organization_id"`
	OrgName        string         `json:"org_name"`
	Permission     OrgMemberRole  `json:"permission"`
	SourceTenantID uint64         `json:"source_tenant_id"`
	SharedAt       time.Time      `json:"shared_at"`
}
