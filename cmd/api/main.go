package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/joho/godotenv"
)

type Todo struct {
	ID        int64     `json:"id,omitempty"`
	Title     string    `json:"title,omitempty"`
	IsDone    bool      `json:"is_done,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

type SupabaseCRUD struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

func NewSupabaseCRUD(baseURL, apiKey string) *SupabaseCRUD {
	return &SupabaseCRUD{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Client:  &http.Client{Timeout: 10 * time.Second},
	}
}

func (s *SupabaseCRUD) doRequest(method, path string, body any, prefer string) ([]byte, error) {
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, s.BaseURL+"/rest/v1"+path, payload)
	if err != nil {
		return nil, err
	}

	req.Header.Set("apikey", s.APIKey)
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	req.Header.Set("Content-Type", "application/json")
	if prefer != "" {
		req.Header.Set("Prefer", prefer)
	}

	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("supabase error (%d): %s", resp.StatusCode, string(respBody))
	}

	return respBody, nil
}

// CREATE
func (s *SupabaseCRUD) CreateTodo(title string) ([]Todo, error) {
	input := map[string]any{"title": title}
	raw, err := s.doRequest(http.MethodPost, "/todos", input, "return=representation")
	if err != nil {
		return nil, err
	}
	var created []Todo
	return created, json.Unmarshal(raw, &created)
}

// READ
func (s *SupabaseCRUD) ListTodos() ([]Todo, error) {
	raw, err := s.doRequest(http.MethodGet, "/todos?select=id,title,is_done,created_at&order=created_at.desc", nil, "")
	if err != nil {
		return nil, err
	}
	var todos []Todo
	return todos, json.Unmarshal(raw, &todos)
}

// UPDATE
func (s *SupabaseCRUD) UpdateTodoDone(id int64, isDone bool) ([]Todo, error) {
	patch := map[string]any{"is_done": isDone}
	path := fmt.Sprintf("/todos?id=eq.%d", id)
	raw, err := s.doRequest(http.MethodPatch, path, patch, "return=representation")
	if err != nil {
		return nil, err
	}
	var updated []Todo
	return updated, json.Unmarshal(raw, &updated)
}

// DELETE
func (s *SupabaseCRUD) DeleteTodo(id int64) error {
	path := fmt.Sprintf("/todos?id=eq.%d", id)
	_, err := s.doRequest(http.MethodDelete, path, nil, "")
	return err
}

func main() {
	// Muat file .env (abaikan jika file tidak ditemukan, mis. di production)
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		log.Printf("warning: gagal memuat .env: %v", err)
	}

	baseURL := os.Getenv("SUPABASE_URL")
	apiKey := os.Getenv("SUPABASE_KEY")
	if baseURL == "" || apiKey == "" {
		log.Fatal("SUPABASE_URL dan SUPABASE_KEY wajib di-set di .env atau environment variable.")
	}

	db := NewSupabaseCRUD(baseURL, apiKey)

	// 1. Create
	created, err := db.CreateTodo("Belajar CRUD Golang + Supabase")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Created: %+v\n", created)

	// 2. Read
	todos, err := db.ListTodos()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Total todos: %d\n", len(todos))

	if len(created) > 0 {
		id := created[0].ID

		// 3. Update
		updated, err := db.UpdateTodoDone(id, true)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Updated: %+v\n", updated)

		// 4. Delete
		if err := db.DeleteTodo(id); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Deleted id=%d\n", id)
	}
}