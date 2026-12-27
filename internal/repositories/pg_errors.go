package repositories

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ValidationError represents a pre-query or constraint validation failure with HTTP status.
type ValidationError struct {
	Field      string
	Message    string
	StatusCode int
}

func (e *ValidationError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("%s: %s", e.Field, e.Message)
	}
	return e.Message
}

func newUUIDValidationError(field, got string) error {
	return &ValidationError{
		Field:      field,
		Message:    fmt.Sprintf("harus berupa UUID yang valid (diterima: %q)", got),
		StatusCode: http.StatusBadRequest,
	}
}

// MapPGError converts PostgreSQL and validation errors into clear HTTP status codes and field-aware messages.
func MapPGError(err error, defaultStatus int) (int, string) {
	if err == nil {
		return http.StatusOK, ""
	}
	var valErr *ValidationError
	if errors.As(err, &valErr) {
		status := valErr.StatusCode
		if status == 0 {
			status = http.StatusBadRequest
		}
		return status, valErr.Error()
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		fieldHint := inferFieldFromPGError(pgErr)
		switch pgErr.Code {
		case "22P02":
			if fieldHint != "" {
				return http.StatusBadRequest, fmt.Sprintf("Format UUID atau tipe data tidak valid pada field %s (SQLSTATE 22P02)", fieldHint)
			}
			return http.StatusBadRequest, fmt.Sprintf("Format UUID atau tipe data tidak valid (SQLSTATE 22P02): %s", pgErr.Message)
		case "23503":
			if fieldHint != "" {
				return http.StatusBadRequest, fmt.Sprintf("Referensi %s tidak ditemukan atau bukan milik company aktif (SQLSTATE 23503)", fieldHint)
			}
			return http.StatusBadRequest, fmt.Sprintf("Referensi relasi tidak ditemukan (SQLSTATE 23503): %s", pgErr.Detail)
		case "23505":
			if fieldHint != "" {
				return http.StatusConflict, fmt.Sprintf("Data duplikat pada %s sudah terdaftar (SQLSTATE 23505)", fieldHint)
			}
			return http.StatusConflict, fmt.Sprintf("Data duplikat sudah terdaftar (SQLSTATE 23505): %s", pgErr.Detail)
		}
	}

	if defaultStatus == 0 {
		defaultStatus = http.StatusBadRequest
	}
	return defaultStatus, err.Error()
}

func inferFieldFromPGError(pgErr *pgconn.PgError) string {
	if pgErr.ColumnName != "" {
		return pgErr.ColumnName
	}
	c := strings.ToLower(pgErr.ConstraintName + " " + pgErr.Detail + " " + pgErr.Message)
	knownFields := []string{
		"period_id", "party_id", "account_id", "asset_account_id",
		"expense_account_id", "accum_depr_account_id", "bank_account_id",
		"document_id", "payment_id", "fixed_asset_id", "journal_id",
		"tax_code_id", "dimension_id", "journal_line_id", "bank_transaction_id",
		"reversal_of_id", "doc_number", "payment_number", "asset_code",
		"journal_number", "code",
	}
	for _, f := range knownFields {
		if strings.Contains(c, f) {
			return f
		}
	}
	return pgErr.ConstraintName
}
