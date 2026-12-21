package knowledgetools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type wikiFlagIssueTool struct {
	BaseTool
	wikiService      interfaces.WikiPageService
	kbIDs            []string
	routes           *WikiRouteResolver
	knowledgeService interfaces.KnowledgeService
	searchTargets    types.SearchTargets
	scopeEnforced    bool
}

func NewWikiFlagIssueTool(
	wikiService interfaces.WikiPageService,
	kbIDs []string,
	routes ...*WikiRouteResolver,
) *wikiFlagIssueTool {
	return &wikiFlagIssueTool{
		BaseTool: NewBaseTool(
			ToolWikiFlagIssue,
			`Flag a wiki page that contains errors, mixed entities, or outdated information.
Use this tool when you or the user identifies that a wiki page is factually incorrect or wrongly merged (e.g., a page contains information about two different products).
This will log an issue for human review or automated maintenance.`,
			json.RawMessage(`{
  "type": "object",
  "properties": {
    "knowledge_base_id": {
      "type": "string",
      "description": "Optional kb://N handle from search/read results to disambiguate the slug."
    },
    "slug": {
      "type": "string",
      "description": "The slug of the wiki page that has an issue (e.g. 'entity/hunyuan-damoxing')"
    },
    "issue_type": {
      "type": "string",
      "enum": ["mixed_entities", "contradictory_facts", "out_of_date", "other"],
      "description": "The category of the issue"
    },
    "description": {
      "type": "string",
      "description": "A detailed explanation of what is wrong with the page and what should be fixed."
    },
    "suspected_knowledge_ids": {
      "type": "array",
      "items": { "type": "string" },
      "description": "Optional list of doc://N document handles from the <sources> `+
				`block that you suspect are causing the pollution or error."
    }
  },
  "required": ["slug", "issue_type", "description"]
}`),
		),
		wikiService: wikiService,
		kbIDs:       kbIDs,
		routes:      firstWikiRoute(routes),
	}
}

func (t *wikiFlagIssueTool) WithKnowledgeScope(
	knowledgeService interfaces.KnowledgeService,
	searchTargets types.SearchTargets,
) *wikiFlagIssueTool {
	t.knowledgeService = knowledgeService
	t.searchTargets = searchTargets
	t.scopeEnforced = true
	return t
}

func (t *wikiFlagIssueTool) Execute(ctx context.Context, args json.RawMessage) (*Result, error) {
	var params struct {
		KnowledgeBaseID       string   `json:"knowledge_base_id"`
		Slug                  string   `json:"slug"`
		IssueType             string   `json:"issue_type"`
		Description           string   `json:"description"`
		SuspectedKnowledgeIDs []string `json:"suspected_knowledge_ids"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return &Result{Success: false, Error: "Invalid parameters: " + err.Error()}, nil
	}

	slug := strings.TrimSpace(params.Slug)
	normalizedSlug, slugErr := normalizeAndValidateWikiSlug(slug)
	if slugErr != nil {
		return &Result{Success: false, Error: slugErr.Error()}, nil
	}
	slug = normalizedSlug

	if len(t.kbIDs) == 0 {
		return &Result{Success: false, Error: "No knowledge bases available for issue tracking"}, nil
	}

	kbIDs, scopeErr := wikiMutationKBs(t.kbIDs, params.KnowledgeBaseID)
	if scopeErr != nil {
		return &Result{Success: false, Error: scopeErr.Error()}, nil
	}

	page, kbID, err := resolveUniqueWikiPage(ctx, t.wikiService, slug, kbIDs, t.routes)
	if err != nil {
		return &Result{Success: false, Error: err.Error()}, nil
	}
	suspectedKnowledgeIDs := params.SuspectedKnowledgeIDs
	if t.scopeEnforced && len(suspectedKnowledgeIDs) > 0 {
		resolved := make([]string, 0, len(suspectedKnowledgeIDs))
		for _, ref := range suspectedKnowledgeIDs {
			id, _ := types.ParseWikiSourceRef(ref)
			if id == "" {
				continue
			}
			doc, err := authorizeKnowledgeInSearchTargets(ctx, t.searchTargets, id, t.knowledgeService)
			if err != nil {
				return &Result{Success: false, Error: "Invalid suspected_knowledge_ids: " + err.Error()}, nil
			}
			resolved = append(resolved, doc.ID)
		}
		suspectedKnowledgeIDs = dedupNonEmptyStrings(resolved)
	}

	issue := &types.WikiPageIssue{
		TenantID:              page.TenantID,
		KnowledgeBaseID:       kbID,
		Slug:                  slug,
		IssueType:             params.IssueType,
		Description:           params.Description,
		SuspectedKnowledgeIDs: suspectedKnowledgeIDs,
		ReportedBy:            "wiki-researcher-agent",
		Status:                "pending",
	}

	_, err = t.wikiService.CreateIssue(ctx, issue)
	if err != nil {
		return &Result{Success: false, Error: "Failed to create issue: " + err.Error()}, nil
	}

	return &Result{
		Success: true,
		Output:  fmt.Sprintf("Successfully flagged issue for %s. A maintenance ticket has been created for review.", slug),
	}, nil
}

func normalizeAndValidateWikiSlug(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "-")
	if s == "" {
		return "", errors.New("slug is required and must be non-empty")
	}
	if strings.Contains(s, "//") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
		return "", fmt.Errorf("invalid slug %q: '/' separators are malformed", raw)
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '/':
		case r >= 0x4E00 && r <= 0x9FFF: // keep CJK characters
		default:
			return "", fmt.Errorf(
				"invalid slug %q: character %q is not allowed (use lowercase letters, digits, '-', '/', or CJK)",
				raw, string(r),
			)
		}
	}
	return s, nil
}
