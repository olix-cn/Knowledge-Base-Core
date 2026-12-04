package tabular

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// DatasetName is the stable table name used in generated knowledge metadata.
const DatasetName = "dataset"

// Reader loads an already authorized document for metadata extraction.
// Each reader uses unique table names so concurrent workers cannot share or
// drop another worker's tables.
type Reader struct {
	fileService    interfaces.FileService
	db             *sql.DB
	tableNamespace string
	createdTables  []string
	loadedTables   map[string]bool
}

func NewReader(db *sql.DB, files interfaces.FileService) *Reader {
	return &Reader{db: db, fileService: files, tableNamespace: strings.ReplaceAll(uuid.NewString(), "-", ""), loadedTables: make(map[string]bool)}
}

// excelSheetNameColumn is the name of the synthetic column that identifies
// which Excel sheet a row came from when multiple sheets are unioned together.
const excelSheetNameColumn = "__sheet_name"

// legacyXLSMagic is the OLE2/CFB compound-document signature that binary BIFF
// .xls workbooks start with ("D0 CF 11 E0 A1 B1 1A E1").
//
// DuckDB's excel extension only reads the ZIP-based OOXML container
// (.xlsx/.xlsm). A genuine .xls is converted before read_xlsx; if that
// conversion fails, the caller gets an actionable error instead of
// "No xl/workbook.xml found in xlsx file".
var legacyXLSMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// hasLegacyXLSContainer reports whether path holds an OLE2 compound document,
// i.e. a binary BIFF .xls workbook.
//
// The sniff is by content, not by extension: a .xls that is really a renamed
// .xlsx is a ZIP archive and returns false, so it keeps loading through the
// normal read_xlsx path. Unreadable or truncated files also return false and
// are left to DuckDB to report.
func hasLegacyXLSContainer(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	head := make([]byte, len(legacyXLSMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, legacyXLSMagic)
}

// errLegacyBinaryXLS is returned when a binary .xls workbook cannot be
// converted to .xlsx. Naming the conversion the caller can still do beats
// DuckDB's "No xl/workbook.xml found in xlsx file".
func errLegacyBinaryXLS() error {
	return fmt.Errorf(
		"legacy binary .xls workbooks are not supported by data analysis: " +
			"only the ZIP-based .xlsx format can be read; " +
			"re-save the workbook as .xlsx (or export the sheet as .csv) and upload it again",
	)
}

// sqlSingleQuoteEscape escapes single quotes in a string so it can be safely
// embedded inside a single-quoted SQL literal.
func sqlSingleQuoteEscape(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// recordCreatedTable records a cleanup candidate, not proof that CREATE succeeded.
func (t *Reader) recordCreatedTable(tableName string) {
	for _, name := range t.createdTables {
		if name == tableName {
			return
		}
	}
	t.createdTables = append(t.createdTables, tableName)
}

// Cleanup cleans up the session-specific schema
func (t *Reader) Cleanup(ctx context.Context) {
	if len(t.createdTables) == 0 {
		logger.Infof(ctx, "[Tabular] No tables to clean up for reader: %s", t.tableNamespace)
		return
	}

	logger.Infof(ctx, "[Tabular] Cleaning up %d tables for reader: %s", len(t.createdTables), t.tableNamespace)

	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	for _, tableName := range t.createdTables {
		dropSQL := fmt.Sprintf("DROP TABLE IF EXISTS \"%s\"", tableName)
		if _, err := t.db.ExecContext(cleanupCtx, dropSQL); err != nil {
			logger.Errorf(ctx, "[Tabular] Failed to drop table '%s': %v", tableName, err)
			// Continue to drop other tables even if one fails
			continue
		}
		logger.Infof(ctx, "[Tabular] Successfully dropped table '%s'", tableName)
	}

	// Reset both cleanup tracking and successful-load state.
	t.createdTables = nil
	clear(t.loadedTables)
}

// TableSchema represents the schema information of a table
type TableSchema struct {
	TableName string                 `json:"table_name"`
	Columns   []ColumnInfo           `json:"columns"`
	RowCount  int64                  `json:"row_count"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
}

// ColumnInfo represents information about a single column
type ColumnInfo struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable string `json:"nullable"`
}

// LoadFromCSV loads data from a CSV file into a DuckDB table and returns the table schema
// Parameters:
//   - ctx: context for cancellation and timeout
//   - filename: path to the CSV file
//   - tableName: name of the table to create
//
// Returns:
//   - *TableSchema: schema information of the created table
//   - error: any error that occurred during the operation
func (t *Reader) LoadFromCSV(ctx context.Context, filename string, tableName string) (*TableSchema, error) {
	logger.Infof(ctx, "[Tabular] Loading CSV file '%s' into table '%s' for reader %s", filename, tableName, t.tableNamespace)

	if !t.loadedTables[tableName] {
		csvPath, cleanup, err := prepareCSVForDuckDB(ctx, filename)
		if err != nil {
			return nil, fmt.Errorf("failed to prepare CSV for DuckDB: %w", err)
		}
		defer cleanup()
		// Keep cleanup tracking even if CREATE fails; only successful creation
		// makes the table reusable by a later call.
		t.recordCreatedTable(tableName)
		// Create table from CSV using DuckDB's read_csv_auto function
		// with explicit header detection and VARCHAR coercion to align with
		// Excel loading behavior.
		// Table will be created in the session schema
		createTableSQL := fmt.Sprintf(
			"CREATE TABLE \"%s\" AS SELECT * FROM read_csv_auto('%s', header=true, all_varchar=true)",
			tableName, sqlSingleQuoteEscape(csvPath),
		)

		_, err = t.db.ExecContext(ctx, createTableSQL)
		if err != nil {
			logger.Errorf(ctx, "[Tabular] Failed to create table from CSV: %v", err)
			return nil, fmt.Errorf("failed to create table from CSV: %w", err)
		}
		t.loadedTables[tableName] = true

		logger.Infof(ctx, "[Tabular] Successfully created table '%s' from CSV file in reader %s", tableName, t.tableNamespace)
	}

	// Get and return the table schema
	return t.LoadFromTable(ctx, tableName)
}

// LoadFromExcel loads data from an Excel file into a DuckDB table and returns the table schema.
//
// Multi-sheet workbooks are supported: XLSX sheets containing only formatting
// are skipped; rows from the remaining sheets are unioned (UNION ALL BY NAME) into a
// single table. A synthetic '__sheet_name' column is added so downstream SQL
// can filter / aggregate per sheet. If spatial metadata is unavailable, sheet
// names are read from the workbook itself rather than silently omitting sheets.
//
// Parameters:
//   - ctx: context for cancellation and timeout
//   - filename: path to the Excel file
//   - tableName: name of the table to create
//
// Returns:
//   - *TableSchema: schema information of the created table
//   - error: any error that occurred during the operation
//
// Note: requires the DuckDB 'excel' extension (for read_xlsx). Sheet discovery
// uses 'spatial' (st_read_meta) when available, with OOXML metadata as a fallback.
//
// Binary BIFF .xls workbooks are converted to a temporary .xlsx before DuckDB
// is touched. The excel extension only reads the ZIP-based OOXML container, so
// a real .xls would otherwise surface as "No xl/workbook.xml found in xlsx
// file". A workbook that cannot be converted returns an actionable error.
func (t *Reader) LoadFromExcel(ctx context.Context, filename string, tableName string) (*TableSchema, error) {
	logger.Infof(ctx, "[Tabular] Loading Excel file '%s' into table '%s' for reader %s", filename, tableName, t.tableNamespace)

	if !t.loadedTables[tableName] {
		if hasLegacyXLSContainer(filename) {
			prepared, cleanup, err := prepareExcelForDuckDB(filename)
			if err != nil {
				logger.Warnf(ctx,
					"[Tabular] Could not convert legacy binary .xls workbook '%s' (session=%s): %v",
					filename, t.tableNamespace, err,
				)
				return nil, errLegacyBinaryXLS()
			}
			defer cleanup()
			filename = prepared
		}

		t.recordCreatedTable(tableName)
		sheetNames, enumErr := t.listExcelSheets(ctx, filename)
		if enumErr != nil {
			return nil, fmt.Errorf("failed to enumerate Excel worksheets: %w", enumErr)
		}
		if len(sheetNames) > 0 && strings.EqualFold(filepath.Ext(filename), ".xlsx") {
			filtered, err := filterEmptyExcelSheets(ctx, filename, sheetNames)
			switch {
			case err != nil && ctx.Err() != nil:
				return nil, fmt.Errorf("inspect Excel worksheets: %w", err)
			case err != nil:
				// The preflight is best-effort: keep loading every sheet as before.
				logger.Warnf(ctx,
					"[Tabular] Could not inspect worksheets of '%s' (session=%s): %v. Keeping all sheets.",
					filename, t.tableNamespace, err,
				)
			case len(filtered) == 0:
				return nil, fmt.Errorf("excel workbook contains no non-empty worksheets")
			default:
				sheetNames = filtered
			}
		}

		var sheetRanges map[string]string
		if len(sheetNames) > 0 {
			detected, err := detectExcelSheetRanges(ctx, filename, sheetNames)
			switch {
			case err != nil && ctx.Err() != nil:
				return nil, fmt.Errorf("inspect Excel headers: %w", err)
			case err != nil:
				logger.Warnf(ctx,
					"[Tabular] Could not inspect headers of '%s' (session=%s): %v. Using default range.",
					filename, t.tableNamespace, err,
				)
			default:
				sheetRanges = detected
			}
		}

		createTableSQL := buildExcelCreateTableSQLWithRanges(tableName, filename, sheetNames, sheetRanges)

		if _, err := t.db.ExecContext(ctx, createTableSQL); err != nil {
			logger.Errorf(ctx, "[Tabular] Failed to create table from Excel (sheets=%v): %v", sheetNames, err)
			return nil, fmt.Errorf("failed to create table from Excel file (sheets=%v): %w", sheetNames, err)
		}
		t.loadedTables[tableName] = true

		logger.Infof(ctx,
			"[Tabular] Successfully created table '%s' from Excel file in reader %s (sheets=%v)",
			tableName, t.tableNamespace, sheetNames,
		)
	}

	// Get and return the table schema
	return t.LoadFromTable(ctx, tableName)
}

// listExcelSheets preserves workbook order and recovers from unavailable or
// empty spatial metadata by reading sheet names from the OOXML container.
func (t *Reader) listExcelSheets(ctx context.Context, filename string) ([]string, error) {
	names, metaErr := t.listExcelSheetsFromSpatial(ctx, filename)
	if metaErr == nil && len(names) > 0 {
		return names, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if metaErr == nil {
		metaErr = fmt.Errorf("spatial metadata contains no worksheets")
	}
	names, err := listExcelSheetsFromWorkbook(ctx, filename)
	if err != nil {
		return nil, fmt.Errorf("spatial metadata: %v; workbook metadata: %w", metaErr, err)
	}
	logger.Warnf(ctx,
		"[Tabular] Using workbook metadata for '%s' after spatial enumeration failed: %v",
		filename, metaErr,
	)
	return names, nil
}

// listExcelSheetsFromSpatial queries DuckDB's spatial st_read_meta function.
//
// st_read_meta returns a single row whose `layers` column is a LIST of
// STRUCTs (one per layer / sheet). We UNNEST that list and project the
// struct's `name` field to get a flat list of sheet names.
func (t *Reader) listExcelSheetsFromSpatial(ctx context.Context, filename string) ([]string, error) {
	metaSQL := fmt.Sprintf(
		"SELECT UNNEST(layers).name FROM st_read_meta('%s')",
		sqlSingleQuoteEscape(filename),
	)

	rows, err := t.db.QueryContext(ctx, metaSQL)
	if err != nil {
		return nil, fmt.Errorf("failed to query sheet metadata: %w", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("failed to scan sheet name: %w", err)
		}
		if strings.TrimSpace(name) == "" {
			continue
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating sheet metadata rows: %w", err)
	}
	return names, nil
}

// buildExcelCreateTableSQL assembles the CREATE TABLE statement used by
// LoadFromExcel. Exposed at package level (lower-case) to make it trivially
// testable without a live DuckDB connection.
func buildExcelCreateTableSQL(tableName, filename string, sheetNames []string) string {
	return buildExcelCreateTableSQLWithRanges(tableName, filename, sheetNames, nil)
}

// buildExcelCreateTableSQLWithRanges builds the CREATE TABLE statement for
// LoadFromExcel, applying an explicit per-sheet cell range (e.g. "A2:D") only
// to sheets where header detection found leading banner/note rows above the
// real header (#5627). Sheets without a range keep the legacy SQL verbatim.
func buildExcelCreateTableSQLWithRanges(
	tableName, filename string, sheetNames []string, sheetRanges map[string]string,
) string {
	escFile := sqlSingleQuoteEscape(filename)

	// Without an explicit sheet selection, retain the default read_xlsx SQL form.
	if len(sheetNames) == 0 {
		readExpr := buildExcelReadXLSXCall(escFile, "", sheetRanges[""])
		return fmt.Sprintf("CREATE TABLE \"%s\" AS SELECT * FROM %s", tableName, readExpr)
	}

	// Single sheet: keep it simple but still tag the source for consistency
	// with the multi-sheet path.
	if len(sheetNames) == 1 {
		sheet := sheetNames[0]
		escSheet := sqlSingleQuoteEscape(sheet)
		readExpr := buildExcelReadXLSXCall(escFile, escSheet, sheetRanges[sheet])
		return fmt.Sprintf(
			"CREATE TABLE \"%s\" AS SELECT *, '%s' AS %s FROM %s",
			tableName, escSheet, excelSheetNameColumn, readExpr,
		)
	}

	// Multiple sheets: UNION ALL BY NAME tolerates schema differences
	// between sheets (missing columns become NULL, conflicting types are
	// widened).
	parts := make([]string, 0, len(sheetNames))
	for _, sheet := range sheetNames {
		escSheet := sqlSingleQuoteEscape(sheet)
		readExpr := buildExcelReadXLSXCall(escFile, escSheet, sheetRanges[sheet])
		parts = append(parts, fmt.Sprintf(
			"SELECT *, '%s' AS %s FROM %s",
			escSheet, excelSheetNameColumn, readExpr,
		))
	}
	return fmt.Sprintf(
		"CREATE TABLE \"%s\" AS %s",
		tableName,
		strings.Join(parts, "\nUNION ALL BY NAME\n"),
	)
}

func buildExcelReadXLSXCall(escFile, escSheet, cellRange string) string {
	args := make([]string, 0, 6)
	args = append(args, fmt.Sprintf("'%s'", escFile))
	if escSheet != "" {
		args = append(args, fmt.Sprintf("sheet = '%s'", escSheet))
	}
	if cellRange != "" {
		args = append(args, fmt.Sprintf("range = '%s'", sqlSingleQuoteEscape(cellRange)))
	}
	args = append(args, "header=true", "all_varchar=true")
	if cellRange != "" {
		// DuckDB sets stop_at_empty=false whenever range is explicit, which
		// would emit trailing NULL rows up to Excel's 1M-row limit for open
		// ranges like "A2:D".
		args = append(args, "stop_at_empty=true")
	}
	return fmt.Sprintf("read_xlsx(%s)", strings.Join(args, ", "))
}

// LoadFromKnowledge loads data from a Knowledge entity into a DuckDB table and returns the table schema.
// It automatically determines the file type and calls the appropriate loading method.
//
// The source file is first materialized to a local temp file via FileService.GetFile
// so DuckDB's st_read / read_xlsx / read_csv_auto can open it directly. This
// side-steps provider-specific URL schemes (e.g. the local:// URL returned by
// the local file service) that DuckDB's extensions cannot resolve on their own.
//
// Parameters:
//   - ctx: context for cancellation and timeout
//   - knowledge: the Knowledge entity containing file information
//
// Returns:
//   - *TableSchema: schema information of the created table
//   - error: any error that occurred during the operation
func (t *Reader) LoadFromKnowledge(ctx context.Context, knowledge *types.Knowledge) (*TableSchema, error) {
	if knowledge == nil {
		return nil, fmt.Errorf("knowledge cannot be nil")
	}
	tableName := t.tableName()

	// Normalize file type to lowercase for comparison
	fileType := strings.ToLower(knowledge.FileType)

	logger.Infof(ctx, "[Tabular] Loading knowledge '%s' (type: %s) into table '%s' for reader %s",
		knowledge.ID, fileType, tableName, t.tableNamespace)

	localPath, cleanup, err := t.materializeKnowledgeFile(ctx, knowledge)
	if err != nil {
		return nil, fmt.Errorf("failed to materialize knowledge '%s' for DuckDB: %w", knowledge.ID, err)
	}
	defer cleanup()

	switch fileType {
	case "csv":
		return t.LoadFromCSV(ctx, localPath, tableName)
	case "xlsx", "xls":
		return t.LoadFromExcel(ctx, localPath, tableName)
	default:
		logger.Warnf(ctx, "[Tabular] Unsupported file type '%s' for knowledge '%s' in reader %s",
			fileType, knowledge.ID, t.tableNamespace)
		return nil, fmt.Errorf("unsupported file type: %s (supported types: csv, xlsx, xls)", fileType)
	}
}

// materializeKnowledgeFile copies the knowledge's backing blob into a fresh
// temp file on the local filesystem so DuckDB can open it with ordinary path
// semantics. It returns the temp path and a cleanup closure that removes the
// temp file; the closure is always safe to call and is a no-op on failure.
//
// This hides storage-backend-specific URL schemes (local://, oss://, s3://,
// minio://, cos://, …) behind the FileService.GetFile abstraction, so the
// Data Analysis tool works identically across all deployments.
func (t *Reader) materializeKnowledgeFile(ctx context.Context, knowledge *types.Knowledge) (string, func(), error) {
	noop := func() {}

	reader, err := t.fileService.GetFile(ctx, knowledge.FilePath)
	if err != nil {
		return "", noop, fmt.Errorf("failed to open file for knowledge '%s': %w", knowledge.ID, err)
	}
	defer reader.Close()

	// Preserve the file extension so DuckDB's format auto-detection still
	// works (e.g. the CSV reader expects .csv, xlsx reader expects .xlsx).
	suffix := ""
	if ext := strings.ToLower(strings.TrimSpace(knowledge.FileType)); ext != "" {
		suffix = "." + ext
	}

	tmp, err := os.CreateTemp("", "kbcore-tabular-*"+suffix)
	if err != nil {
		return "", noop, fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		// Best-effort cleanup; a missing file is fine, any other error is
		// only logged to avoid masking the original operation's result.
		if err := os.Remove(tmpPath); err != nil && !os.IsNotExist(err) {
			logger.Warnf(ctx, "[Tabular] Failed to remove temp file %s: %v", tmpPath, err)
		}
	}

	if _, err := io.Copy(tmp, materializationReader{ctx: ctx, reader: reader}); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", noop, fmt.Errorf("failed to copy knowledge '%s' to temp file: %w", knowledge.ID, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("failed to finalize temp file for knowledge '%s': %w", knowledge.ID, err)
	}

	logger.Infof(ctx, "[Tabular] Materialized knowledge '%s' to temp file %s for reader %s",
		knowledge.ID, tmpPath, t.tableNamespace)

	return tmpPath, cleanup, nil
}

type materializationReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r materializationReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if contextErr := r.ctx.Err(); contextErr != nil {
		return n, contextErr
	}
	return n, err
}

// LoadFromTable retrieves the schema information of an existing table
// Parameters:
//   - ctx: context for cancellation and timeout
//   - tableName: name of the table to query
//
// Returns:
//   - *TableSchema: schema information of the table
//   - error: any error that occurred during the operation
//
// Note: This function does NOT create the table, it only retrieves schema information
func (t *Reader) LoadFromTable(ctx context.Context, tableName string) (*TableSchema, error) {
	logger.Infof(ctx, "[Tabular] Getting schema for table '%s' in reader %s", tableName, t.tableNamespace)

	// Query to get column information using PRAGMA table_info or DESCRIBE
	schemaSQL := fmt.Sprintf("DESCRIBE \"%s\"", tableName)

	rows, err := t.db.QueryContext(ctx, schemaSQL)
	if err != nil {
		logger.Errorf(ctx, "[Tabular] Failed to get table schema: %v", err)
		return nil, fmt.Errorf("failed to get table schema: %w", err)
	}
	defer rows.Close()

	// Parse column information
	columns := make([]ColumnInfo, 0)
	for rows.Next() {
		var colName, colType, nullable string
		var extra1, extra2, extra3 interface{} // DuckDB DESCRIBE may return additional columns

		// Try to scan with different column counts
		err := rows.Scan(&colName, &colType, &nullable, &extra1, &extra2, &extra3)
		if err != nil {
			// Try with fewer columns
			err = rows.Scan(&colName, &colType, &nullable)
			if err != nil {
				logger.Errorf(ctx, "[Tabular] Failed to scan column info: %v", err)
				return nil, fmt.Errorf("failed to scan column info: %w", err)
			}
		}

		columns = append(columns, ColumnInfo{
			Name:     colName,
			Type:     colType,
			Nullable: nullable,
		})
	}

	if err := rows.Err(); err != nil {
		logger.Errorf(ctx, "[Tabular] Error iterating schema rows: %v", err)
		return nil, fmt.Errorf("error iterating schema rows: %w", err)
	}

	// Get row count
	countSQL := fmt.Sprintf("SELECT COUNT(*) FROM \"%s\"", tableName)
	var rowCount int64
	if err := t.db.QueryRowContext(ctx, countSQL).Scan(&rowCount); err != nil {
		logger.Errorf(ctx, "[Tabular] Failed to get row count: %v", err)
		return nil, fmt.Errorf("failed to get row count: %w", err)
	}

	schema := &TableSchema{
		TableName: tableName,
		Columns:   columns,
		RowCount:  rowCount,
		Metadata: map[string]interface{}{
			"column_count": len(columns),
			"reader_id":    t.tableNamespace,
		},
	}

	logger.Infof(ctx, "[Tabular] Retrieved schema for table '%s' in reader %s: %d columns, %d rows",
		tableName, t.tableNamespace, len(columns), rowCount)

	return schema, nil
}

func (t *Reader) tableName() string {
	// The DuckDB pool is shared by agent turns and background extraction.
	// A document-only (or session-only) name lets overlapping runs collide
	// during CREATE and lets one run's Cleanup drop another run's table.
	return "k_" + t.tableNamespace
}

// Description builds the model-facing schema description. It names the table
// as DatasetName, the identifier the model must use in SQL; the
// physical TableName stays internal.
func (t *TableSchema) Description() string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "Table name: %s\n", DatasetName)
	builder.WriteString(fmt.Sprintf("Columns: %d\n", len(t.Columns)))
	builder.WriteString(fmt.Sprintf("Rows: %d\n\n", t.RowCount))
	builder.WriteString("Column info:\n")

	for _, col := range t.Columns {
		builder.WriteString(fmt.Sprintf("- %s (%s)\n", col.Name, col.Type))
	}

	return builder.String()
}

// Sample fetches only a bounded number of rows from this reader's own table.
func (t *Reader) Sample(ctx context.Context, limit int) ([]map[string]string, error) {
	rows, err := t.db.QueryContext(ctx, fmt.Sprintf(`SELECT * FROM "%s" LIMIT %d`, t.tableName(), limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Get column names
	columns, err := rows.Columns()
	if err != nil {
		logger.Errorf(ctx, "[Tabular] Failed to get columns: %v", err)
		return nil, fmt.Errorf("failed to get columns: %w", err)
	}

	// Process results
	results := make([]map[string]string, 0)
	for rows.Next() {
		columnValues := make([]interface{}, len(columns))
		columnPointers := make([]interface{}, len(columns))
		for i := range columnValues {
			columnPointers[i] = &columnValues[i]
		}

		if err := rows.Scan(columnPointers...); err != nil {
			logger.Errorf(ctx, "[Tabular] Failed to scan row: %v", err)
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		rowMap := make(map[string]string)
		for i, colName := range columns {
			val := columnValues[i]
			// Convert []byte to string for better readability
			if b, ok := val.([]byte); ok {
				rowMap[colName] = string(b)
			} else {
				rowMap[colName] = fmt.Sprintf("%v", val)
			}
		}
		results = append(results, rowMap)
	}

	if err := rows.Err(); err != nil {
		logger.Errorf(ctx, "[Tabular] Error iterating rows: %v", err)
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return results, nil
}
