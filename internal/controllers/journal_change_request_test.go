package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"backend/internal/middleware"
	"backend/internal/models"
	"backend/internal/repositories"
	"backend/internal/utils"
)

type stubCRStore struct {
	items  map[string]models.DataChangeRequest
	notifs []models.AppNotification
}

func (s *stubCRStore) SaveDataChangeRequest(_ context.Context, req models.DataChangeRequest) error {
	s.items[req.ID] = req
	return nil
}
func (s *stubCRStore) GetDataChangeRequest(_ context.Context, id string) (*models.DataChangeRequest, error) {
	item, ok := s.items[id]
	if !ok {
		return nil, &repositories.ValidationError{Field: "id", Message: "not found", StatusCode: http.StatusNotFound}
	}
	cp := item
	return &cp, nil
}
func (s *stubCRStore) ListDataChangeRequests(_ context.Context, companyID string, entityType models.ChangeRequestEntityType, status models.ChangeRequestStatus) ([]models.DataChangeRequest, error) {
	out := []models.DataChangeRequest{}
	for _, it := range s.items {
		if it.CompanyID == companyID && (entityType == "" || it.EntityType == entityType) && (status == "" || it.Status == status) {
			out = append(out, it)
		}
	}
	return out, nil
}
func (s *stubCRStore) CreateNotification(_ context.Context, n models.AppNotification) error {
	s.notifs = append(s.notifs, n)
	return nil
}

type stubCRJournalStore struct {
	entries   map[string]models.JournalEntry
	updateErr error
}

func (s *stubCRJournalStore) GetJournalByID(_ context.Context, companyID, id string) (*models.JournalEntry, error) {
	j, ok := s.entries[id]
	if !ok || j.CompanyID != companyID {
		return nil, &repositories.ValidationError{Field: "journal_id", Message: "not found", StatusCode: http.StatusNotFound}
	}
	cp := j
	return &cp, nil
}
func (s *stubCRJournalStore) UpdateJournal(_ context.Context, entry *models.JournalEntry) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.entries[entry.ID] = *entry
	return nil
}
func (s *stubCRJournalStore) DeleteJournal(_ context.Context, companyID, id string) error {
	delete(s.entries, id)
	return nil
}

func TestChangeRequestJournalUpdateAndErrorMapping(t *testing.T) {
	jStore := &stubCRJournalStore{
		entries: map[string]models.JournalEntry{
			"j-1": {
				ID:            "j-1",
				CompanyID:     "c1",
				PeriodID:      "p-1",
				JournalNumber: "JV-2026-01",
				EntryDate:     time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC),
				Description:   "Draft lama",
				Status:        models.JournalPendingSupervisorApproval,
				CreatedByCode: "STF-001",
				TotalDebit:    utils.Money(500000),
				TotalCredit:   utils.Money(500000),
			},
		},
	}
	crStore := &stubCRStore{
		items: map[string]models.DataChangeRequest{
			"cr-1": {
				ID:              "cr-1",
				CompanyID:       "c1",
				EntityType:      models.ChangeEntityJournal,
				EntityID:        "j-1",
				EntityLabel:     "JV-2026-01",
				Action:          models.ChangeActionUpdate,
				Status:          models.ChangeStatusPendingAdminApproval,
				RequestedByUID:  "uid-spv",
				RequestedByCode: "SPV_001",
				Reason:          "Koreksi deskripsi",
				ProposedPayload: map[string]any{
					"journal_number": "JV-2026-01-REV",
					"description":    "Deskripsi koreksi SPV",
				},
			},
		},
	}
	auditLog := &stubAuditLogger{}
	ctrl := NewChangeRequestController(crStore, jStore, nil, nil)
	ctrl.SetAuditLogger(auditLog)

	admin := &models.AuthContext{CompanyID: "c1", UserCode: "ADM-1", Role: models.RoleAdmin, Status: models.MemberStatusActive}

	// 1. Admin ACC applies UPDATE to journal_entries & records audit log
	req := httptest.NewRequest(http.MethodPost, "/api/v1/change-requests/cr-1/review", bytes.NewBufferString(`{"decision":"approve"}`))
	req.SetPathValue("id", "cr-1")
	req = req.WithContext(middleware.WithAuthContext(req.Context(), admin))
	rec := httptest.NewRecorder()
	ctrl.Review(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve CR got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if jStore.entries["j-1"].JournalNumber != "JV-2026-01-REV" || jStore.entries["j-1"].Description != "Deskripsi koreksi SPV" {
		t.Fatalf("expected updated journal fields, got %+v", jStore.entries["j-1"])
	}
	if len(auditLog.entries) != 1 || auditLog.entries[0].Action != "change_request.approve" {
		t.Fatalf("expected audit log recorded, got %+v", auditLog.entries)
	}

	// 2. Status/version conflict maps cleanly to 409 (not 500)
	crStore.items["cr-2"] = models.DataChangeRequest{
		ID:         "cr-2",
		CompanyID:  "c1",
		EntityType: models.ChangeEntityJournal,
		EntityID:   "j-1",
		Action:     models.ChangeActionUpdate,
		Status:     models.ChangeStatusPendingAdminApproval,
	}
	jStore.updateErr = &repositories.ValidationError{Field: "status", Message: "konflik status", StatusCode: http.StatusConflict}
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/change-requests/cr-2/review", bytes.NewBufferString(`{"decision":"approve"}`))
	req2.SetPathValue("id", "cr-2")
	req2 = req2.WithContext(middleware.WithAuthContext(req2.Context(), admin))
	rec2 := httptest.NewRecorder()
	ctrl.Review(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("status conflict got %d, want 409: %s", rec2.Code, rec2.Body.String())
	}

	// 3. Hydrated total_debit/total_credit serialize cleanly on JournalEntry
	b, _ := json.Marshal(jStore.entries["j-1"])
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["total_debit"] != float64(500000) || m["total_credit"] != float64(500000) {
		t.Fatalf("expected total_debit/credit 500000 in JSON, got %+v", m)
	}
}
