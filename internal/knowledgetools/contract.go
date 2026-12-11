// Package knowledgetools contains the knowledge-only tools from the WeKnora
// agent. Callers supply the authorized search targets for each request.
package knowledgetools

import (
	"context"
	"encoding/json"
)

const (
	ToolSearchKnowledge     = "search_knowledge"
	ToolReadDocument        = "read_document"
	ToolListDocuments       = "list_documents"
	ToolQueryKnowledgeGraph = "query_knowledge_graph"
	ToolWikiReadPage        = "wiki_read_page"
	ToolWikiSearch          = "wiki_search"
	ToolWikiFlagIssue       = "wiki_flag_issue"
)

type Tool interface {
	Name() string
	Description() string
	Parameters() json.RawMessage
	Execute(context.Context, json.RawMessage) (*Result, error)
}

type Result struct {
	Success           bool
	Output            string
	Data              map[string]interface{}
	Error             string
	Images            []string
	ImageDescriptions []string
}
