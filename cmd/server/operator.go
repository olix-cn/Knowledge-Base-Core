package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service"
	"knowledge-base-core/internal/container"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
	"knowledge-base-core/internal/utils"
)

const operatorUsage = `Knowledge Base Core
  knowledge-base-core serve
  knowledge-base-core tenant-create --name NAME
  knowledge-base-core tenant-list
  knowledge-base-core key-create --tenant ID --name NAME --capabilities CAP[,CAP] [--kb-ids ID[,ID] | --all-kbs]
  knowledge-base-core key-create --platform --name NAME --capabilities CAP[,CAP]
  knowledge-base-core key-list (--tenant ID | --platform)
  knowledge-base-core key-revoke (--tenant ID | --platform) --id ID

Run operator commands with access to the Core database and its configured encryption key.
`

type keyRecord struct {
	ID               uint64     `json:"id"`
	Name             string     `json:"name"`
	TenantID         *uint64    `json:"tenant_id,omitempty"`
	Capabilities     []string   `json:"capabilities"`
	KnowledgeBaseIDs []string   `json:"knowledge_base_ids,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	Token            string     `json:"token,omitempty"`
}

func describeKey(key *types.TenantAPIKey) keyRecord {
	return keyRecord{
		ID: key.ID, Name: key.Name, TenantID: key.TenantID,
		Capabilities: key.Capabilities, KnowledgeBaseIDs: key.KnowledgeBaseIDs, ExpiresAt: key.ExpiresAt,
	}
}

func runOperator(ctx context.Context, args []string, out, diagnostics io.Writer) error {
	command := args[0]
	switch command {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, operatorUsage)
		return err
	case "tenant-create", "tenant-list":
	case "key-create", "key-list", "key-revoke":
	default:
		return fmt.Errorf("unknown command %q; use --help", command)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	var name, caps, kbIDs string
	var tenantID, keyID uint64
	var platform, allKBs bool
	var ttl time.Duration
	if command == "tenant-create" || command == "key-create" {
		flags.StringVar(&name, "name", "", "name")
	}
	if strings.HasPrefix(command, "key-") {
		flags.Uint64Var(&tenantID, "tenant", 0, "tenant ID")
		flags.BoolVar(&platform, "platform", false, "platform credential")
	}
	if command == "key-create" {
		flags.StringVar(&caps, "capabilities", "", "comma-separated capabilities")
		flags.StringVar(&kbIDs, "kb-ids", "", "comma-separated knowledge base IDs")
		flags.BoolVar(&allKBs, "all-kbs", false, "explicitly grant access across this tenant's knowledge bases")
		flags.DurationVar(&ttl, "ttl", 0, "expiration interval, such as 720h; zero means no expiration")
	}
	if command == "key-revoke" {
		flags.Uint64Var(&keyID, "id", 0, "key ID")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	name = strings.TrimSpace(name)
	if (command == "tenant-create" || command == "key-create") &&
		(name == "" || utf8.RuneCountInString(name) > 128) {
		return errors.New("--name must contain 1 to 128 characters")
	}
	if strings.HasPrefix(command, "key-") && (tenantID == 0) == !platform {
		return errors.New("set exactly one of --tenant ID or --platform")
	}
	if command == "key-revoke" && keyID == 0 {
		return errors.New("--id must be positive")
	}

	request := interfaces.TenantAPIKeyCreateRequest{TenantID: tenantID, Name: name, ScopeType: types.APIKeyScopeTenant}
	if command == "key-create" {
		if len(utils.GetAESKey()) != 32 {
			return errors.New("configure a 32-byte SYSTEM_AES_KEY before issuing credentials")
		}
		if ttl < 0 {
			return errors.New("--ttl cannot be negative")
		}
		if ttl > 0 {
			expires := time.Now().Add(ttl)
			request.ExpiresAt = &expires
		}
		request.Capabilities = splitList(caps)
		request.KnowledgeBaseIDs = splitList(kbIDs)
		if err := validateCredential(request.Capabilities, request.KnowledgeBaseIDs, platform, allKBs); err != nil {
			return err
		}
		if platform {
			request.ScopeType = types.APIKeyScopePlatform
		}
	}

	db, err := container.OpenOperatorDatabase()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	db = db.WithContext(ctx)
	encode := json.NewEncoder(out)
	type tenantRecord struct {
		ID   uint64 `json:"id"`
		Name string `json:"name"`
	}
	switch command {
	case "tenant-create":
		settings := service.NewSystemSettingService(repository.NewSystemSettingRepository(db), nil, nil, nil)
		tenant := &types.Tenant{Name: name, StorageQuota: service.ResolveDefaultTenantStorageQuota(ctx, settings)}
		err := db.Transaction(func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "postgres" {
				if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "kb-core/tenant/"+name).Error; err != nil {
					return err
				}
			}
			var rows []types.Tenant
			if err := tx.Where("name = ?", name).Limit(2).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 1 || (len(rows) == 1 && rows[0].Status != "active") {
				return errors.New("tenant name is ambiguous or belongs to an inactive tenant; use tenant-list")
			}
			if len(rows) == 1 {
				tenant = &rows[0]
				return nil
			}
			tenants := service.NewTenantService(repository.NewTenantRepository(tx), repository.NewStorageBackendRepository(tx), nil)
			_, err := tenants.CreateTenant(ctx, tenant)
			return err
		})
		if err != nil {
			return err
		}
		return encode.Encode(tenantRecord{tenant.ID, tenant.Name})
	case "tenant-list":
		rows := []tenantRecord{}
		if err := db.Model(&types.Tenant{}).Select("id", "name").Order("id").Find(&rows).Error; err != nil {
			return err
		}
		return encode.Encode(rows)
	}

	keys := service.NewTenantAPIKeyService(repository.NewTenantAPIKeyRepository(db))
	switch command {
	case "key-create":
		if !platform {
			var tenant types.Tenant
			if err := db.Where("id = ? AND status = ?", tenantID, "active").First(&tenant).Error; err != nil {
				return fmt.Errorf("load active tenant: %w", err)
			}
			if len(request.KnowledgeBaseIDs) > 0 {
				var count int64
				if err := db.Model(&types.KnowledgeBase{}).Where("tenant_id = ? AND id IN ?", tenantID, request.KnowledgeBaseIDs).Count(&count).Error; err != nil {
					return err
				}
				if count != int64(len(request.KnowledgeBaseIDs)) {
					return errors.New("one or more knowledge base IDs do not belong to this tenant")
				}
			}
		}
		issued, err := keys.CreateAPIKey(ctx, request)
		if err != nil {
			return err
		}
		row := describeKey(issued.APIKey)
		row.Token = issued.Token
		return encode.Encode(row)
	case "key-list":
		var rows []*types.TenantAPIKey
		var err error
		if platform {
			rows, err = keys.ListPlatformAPIKeys(ctx)
		} else {
			rows, err = keys.ListAPIKeys(ctx, tenantID)
		}
		if err != nil {
			return err
		}
		result := make([]keyRecord, 0, len(rows))
		for _, row := range rows {
			result = append(result, describeKey(row))
		}
		return encode.Encode(result)
	case "key-revoke":
		var err error
		if platform {
			err = keys.RevokePlatformAPIKey(ctx, keyID)
		} else {
			err = keys.RevokeAPIKey(ctx, tenantID, keyID)
		}
		if err != nil {
			return err
		}
		return encode.Encode(map[string]uint64{"revoked_id": keyID})
	}
	return nil
}

func splitList(raw string) []string {
	var result []string
	for _, value := range strings.Split(raw, ",") {
		value = strings.TrimSpace(value)
		if value != "" && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result
}

func validateCredential(caps, kbIDs []string, platform, allKBs bool) error {
	if len(caps) == 0 {
		return errors.New("--capabilities is required")
	}
	if platform && (allKBs || len(kbIDs) > 0) {
		return errors.New("platform credentials cannot have a knowledge base scope")
	}
	if allKBs && len(kbIDs) > 0 {
		return errors.New("--all-kbs and --kb-ids are mutually exclusive")
	}
	for _, raw := range caps {
		switch types.APIKeyCapability(raw) {
		case types.APIKeyCapabilitySystemAuditRead, types.APIKeyCapabilitySystemRuntimeRead, types.APIKeyCapabilitySystemRuntimeManage:
			if platform {
				continue
			}
		case types.APIKeyCapabilityRetrieve, types.APIKeyCapabilityDownload, types.APIKeyCapabilityIngest:
			if !platform {
				if len(kbIDs) == 0 && !allKBs {
					return fmt.Errorf("%s requires --kb-ids or explicit --all-kbs", raw)
				}
				continue
			}
		case types.APIKeyCapabilityManageKnowledgeBases, types.APIKeyCapabilityManageModels,
			types.APIKeyCapabilityManageDataSources, types.APIKeyCapabilityManageVectorStores,
			types.APIKeyCapabilityManageStorageBackends, types.APIKeyCapabilityManageTenantSettings:
			if !platform {
				continue
			}
		}
		return fmt.Errorf("capability %q is not available for this credential type", raw)
	}
	return nil
}
