package types

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/storageallowlist"
	"knowledge-base-core/internal/utils"
)

const (
	StorageBackendSourceUser     = "user"
	StorageBackendSourceEnv      = "env"
	StorageBackendStatusActive   = "active"
	StorageBackendStatusDisabled = "disabled"
)

// StorageBackend is one concrete file/object storage instance. A workspace may
// register multiple instances of the same provider and bind each knowledge base
// to a different instance.
type StorageBackend struct {
	ID          string               `json:"id" gorm:"type:varchar(36);primaryKey"`
	TenantID    uint64               `json:"tenant_id" gorm:"not null;index"`
	Name        string               `json:"name" gorm:"type:varchar(255);not null"`
	Provider    string               `json:"provider" gorm:"type:varchar(32);not null;index"`
	Config      StorageBackendConfig `json:"config" gorm:"type:json"`
	Source      string               `json:"source" gorm:"type:varchar(16);not null;default:'user'"`
	Status      string               `json:"status" gorm:"type:varchar(16);not null;default:'active'"`
	LegacyAlias bool                 `json:"legacy_alias" gorm:"not null;default:false"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
	DeletedAt   gorm.DeletedAt       `json:"deleted_at" gorm:"index"`
}

func (StorageBackend) TableName() string { return "storage_backends" }

func (b *StorageBackend) BeforeCreate(_ *gorm.DB) error {
	if b.ID == "" {
		b.ID = uuid.NewString()
	}
	if b.Source == "" {
		b.Source = StorageBackendSourceUser
	}
	if b.Status == "" {
		b.Status = StorageBackendStatusActive
	}
	return nil
}

func (b *StorageBackend) Validate() error {
	if b.TenantID == 0 {
		return errors.NewValidationError("tenant_id is required")
	}
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" {
		return errors.NewValidationError("name is required")
	}
	b.Provider = strings.ToLower(strings.TrimSpace(b.Provider))
	if !storageallowlist.IsAllowed(b.Provider) {
		return errors.NewValidationError(fmt.Sprintf("storage provider %q is not allowed", b.Provider))
	}
	if !isSupportedStorageBackendProvider(b.Provider) {
		return errors.NewValidationError(fmt.Sprintf("unsupported storage provider: %s", b.Provider))
	}
	if b.Status == "" {
		b.Status = StorageBackendStatusActive
	}
	if b.Status != StorageBackendStatusActive && b.Status != StorageBackendStatusDisabled {
		return errors.NewValidationError("status must be active or disabled")
	}
	return b.Config.ValidateForProvider(b.Provider)
}

func isSupportedStorageBackendProvider(provider string) bool {
	for _, candidate := range storageallowlist.Supported() {
		if provider == candidate {
			return true
		}
	}
	return false
}

// StorageBackendConfig is the normalized union of provider-specific storage
// settings. AccessKeyID/SecretAccessKey map to COS SecretID/SecretKey and to
// the access/secret key pair used by S3-compatible providers.
type StorageBackendConfig struct {
	Mode            string `json:"mode,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	Region          string `json:"region,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	BucketName      string `json:"bucket_name,omitempty"`
	PathPrefix      string `json:"path_prefix,omitempty"`
	AppID           string `json:"app_id,omitempty"`
	UseSSL          bool   `json:"use_ssl,omitempty"`
	ForcePathStyle  bool   `json:"force_path_style,omitempty"`
	UseTempBucket   bool   `json:"use_temp_bucket,omitempty"`
	TempBucketName  string `json:"temp_bucket_name,omitempty"`
	TempRegion      string `json:"temp_region,omitempty"`
}

func (c StorageBackendConfig) Value() (driver.Value, error) {
	if key := utils.GetAESKey(); key != nil {
		if c.AccessKeyID != "" {
			if encrypted, err := utils.EncryptAESGCM(c.AccessKeyID, key); err == nil {
				c.AccessKeyID = encrypted
			}
		}
		if c.SecretAccessKey != "" {
			if encrypted, err := utils.EncryptAESGCM(c.SecretAccessKey, key); err == nil {
				c.SecretAccessKey = encrypted
			}
		}
	}
	return json.Marshal(c)
}

func (c *StorageBackendConfig) Scan(value interface{}) error {
	if value == nil {
		return nil
	}
	b, ok := value.([]byte)
	if !ok {
		return nil
	}
	if err := json.Unmarshal(b, c); err != nil {
		return err
	}
	accessKey, err := utils.DecryptStoredSecret(c.AccessKeyID)
	if err != nil {
		return fmt.Errorf("decrypt storage backend access key: %w", err)
	}
	secretKey, err := utils.DecryptStoredSecret(c.SecretAccessKey)
	if err != nil {
		return fmt.Errorf("decrypt storage backend secret key: %w", err)
	}
	c.AccessKeyID = accessKey
	c.SecretAccessKey = secretKey
	return nil
}

func (c StorageBackendConfig) MaskSensitiveFields() StorageBackendConfig {
	out := c
	if out.AccessKeyID != "" {
		out.AccessKeyID = RedactedSecretPlaceholder
	}
	if out.SecretAccessKey != "" {
		out.SecretAccessKey = RedactedSecretPlaceholder
	}
	return out
}

func (c StorageBackendConfig) MergeSecrets(existing StorageBackendConfig) StorageBackendConfig {
	c.AccessKeyID = PreserveIfRedacted(c.AccessKeyID, existing.AccessKeyID)
	c.SecretAccessKey = PreserveIfRedacted(c.SecretAccessKey, existing.SecretAccessKey)
	return c
}

func (c StorageBackendConfig) ValidateForProvider(provider string) error {
	prefix := strings.ReplaceAll(strings.TrimSpace(c.PathPrefix), "\\", "/")
	cleanPrefix := path.Clean(prefix)
	if strings.HasPrefix(prefix, "/") || cleanPrefix == ".." || strings.HasPrefix(cleanPrefix, "../") {
		return errors.NewValidationError("path_prefix must be a relative path without parent traversal")
	}
	required := func(name, value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.NewValidationError(name + " is required")
		}
		return nil
	}
	switch provider {
	case "minio":
		if c.Mode == "" {
			c.Mode = "remote"
		}
		if c.Mode != "docker" {
			for name, value := range map[string]string{"endpoint": c.Endpoint, "access_key_id": c.AccessKeyID, "secret_access_key": c.SecretAccessKey} {
				if err := required(name, value); err != nil {
					return err
				}
			}
		}
		return required("bucket_name", c.BucketName)
	default:
		return errors.NewValidationError("only minio is supported")
	}
}

// LocationKey identifies the physical destination. Credentials deliberately do
// not participate so they can be rotated without changing object identity.
func (c StorageBackendConfig) LocationKey(provider string) string {
	mode := strings.TrimSpace(c.Mode)
	if provider == "minio" && mode == "" {
		mode = "remote"
	}
	return strings.Join([]string{provider, mode, strings.TrimSpace(c.Endpoint), strings.TrimSpace(c.Region), strings.TrimSpace(c.BucketName), strings.Trim(strings.TrimSpace(c.PathPrefix), "/")}, "|")
}

// ToStorageEngineConfig adapts the instance model to the existing provider
// implementations while those implementations are progressively normalized.
func (b StorageBackend) ToStorageEngineConfig() *StorageEngineConfig {
	c := b.Config
	result := &StorageEngineConfig{DefaultProvider: b.Provider}
	switch b.Provider {
	case "minio":
		mode := c.Mode
		if mode == "" {
			mode = "remote"
		}
		result.MinIO = &MinIOEngineConfig{Mode: mode, Endpoint: c.Endpoint, AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, BucketName: c.BucketName, UseSSL: c.UseSSL, PathPrefix: c.PathPrefix}
	}
	return result
}

func NewStorageBackendResponse(backend *StorageBackend) StorageBackend {
	out := *backend
	out.Config = backend.Config.MaskSensitiveFields()
	return out
}

// StorageBackendFromLegacy projects one provider entry from the old workspace
// singleton JSON into the multi-instance model.
func StorageBackendFromLegacy(tenantID uint64, provider string, legacy *StorageEngineConfig) *StorageBackend {
	if legacy == nil {
		return nil
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	b := &StorageBackend{TenantID: tenantID, Provider: provider, Source: StorageBackendSourceUser, Status: StorageBackendStatusActive, LegacyAlias: true}
	switch provider {
	case "minio":
		if legacy.MinIO == nil {
			return nil
		}
		c := legacy.MinIO
		b.Name = "MinIO"
		b.Config = StorageBackendConfig{Mode: c.Mode, Endpoint: c.Endpoint, AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, BucketName: c.BucketName, UseSSL: c.UseSSL, PathPrefix: c.PathPrefix}
	default:
		return nil
	}
	return b
}

// StorageBackendFromEnvironment snapshots the process-wide storage backend for
// a workspace. The row is read-only in the UI and keeps env-only deployments
// on the same instance-resolution path as user-managed backends.
func StorageBackendFromEnvironment(tenantID uint64) *StorageBackend {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_TYPE")))
	if provider == "" {
		provider = "minio"
	}
	b := &StorageBackend{
		TenantID: tenantID, Name: "System " + strings.ToUpper(provider), Provider: provider,
		Source: StorageBackendSourceEnv, Status: StorageBackendStatusActive, LegacyAlias: true,
	}
	switch provider {
	case "minio":
		b.Config = StorageBackendConfig{Mode: "remote", Endpoint: os.Getenv("MINIO_ENDPOINT"), AccessKeyID: os.Getenv("MINIO_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("MINIO_SECRET_ACCESS_KEY"), BucketName: os.Getenv("MINIO_BUCKET_NAME"), PathPrefix: os.Getenv("MINIO_PATH_PREFIX"), UseSSL: strings.EqualFold(os.Getenv("MINIO_USE_SSL"), "true")}
	default:
		return nil
	}
	return b
}
