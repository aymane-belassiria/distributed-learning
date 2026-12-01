package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	hrv1 "github.com/aymane-belassiria/hr-platform/gen/go/hr/v1"
	"google.golang.org/grpc"
)

// ---- fakes ----

type fakeEmployees struct {
	listCalls   int
	listResp    *hrv1.ListEmployeesResponse
	listErr     error
	createCalls int
	createResp  *hrv1.CreateEmployeeResponse
	createErr   error
}

func (f *fakeEmployees) ListEmployees(context.Context, *hrv1.ListEmployeesRequest, ...grpc.CallOption) (*hrv1.ListEmployeesResponse, error) {
	f.listCalls++
	return f.listResp, f.listErr
}

func (f *fakeEmployees) GetEmployee(context.Context, *hrv1.GetEmployeeRequest, ...grpc.CallOption) (*hrv1.GetEmployeeResponse, error) {
	return nil, errors.New("GetEmployee not used in these tests")
}

func (f *fakeEmployees) CreateEmployee(context.Context, *hrv1.CreateEmployeeRequest, ...grpc.CallOption) (*hrv1.CreateEmployeeResponse, error) {
	f.createCalls++
	return f.createResp, f.createErr
}

type fakeStore struct {
	values  map[string][]byte
	getErr  error
	setErr  error
	delErr  error
	gets    int
	sets    int
	deletes int
}

func (s *fakeStore) Get(_ context.Context, key string) ([]byte, bool, error) {
	s.gets++
	if s.getErr != nil {
		return nil, false, s.getErr
	}
	b, ok := s.values[key]
	return b, ok, nil
}

func (s *fakeStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.sets++
	if s.setErr != nil {
		return s.setErr
	}
	s.values[key] = value
	return nil
}

func (s *fakeStore) Delete(_ context.Context, key string) error {
	s.deletes++
	if s.delErr != nil {
		return s.delErr
	}
	delete(s.values, key)
	return nil
}

// ---- tests ----

func TestListEmployeesCacheAside(t *testing.T) {
	client := &fakeEmployees{
		listResp: &hrv1.ListEmployeesResponse{
			Employees: []*hrv1.Employee{{Id: "emp-1", EmployeeCode: "EMP-1", FirstName: "Amine"}},
		},
	}
	store := &fakeStore{values: map[string][]byte{}}
	routes := New(client, store).Routes()

	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/employees", nil)
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		return rec
	}

	// First call: cache miss -> load from gRPC and store the result.
	first := call()
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", first.Code)
	}
	if got := first.Header().Get("X-Cache"); got != "MISS" {
		t.Fatalf("first X-Cache = %q, want MISS", got)
	}
	if client.listCalls != 1 {
		t.Fatalf("first call: listCalls = %d, want 1", client.listCalls)
	}
	if store.sets != 1 {
		t.Fatalf("first call: sets = %d, want 1", store.sets)
	}
	if _, ok := store.values[employeesListKey]; !ok {
		t.Fatalf("first call: key %q not stored", employeesListKey)
	}

	// Second call: cache hit -> must NOT call gRPC again.
	second := call()
	if got := second.Header().Get("X-Cache"); got != "HIT" {
		t.Fatalf("second X-Cache = %q, want HIT", got)
	}
	if client.listCalls != 1 {
		t.Fatalf("second call: listCalls = %d, want 1 (hit must skip the load)", client.listCalls)
	}
	if second.Body.String() != first.Body.String() {
		t.Fatalf("hit body differs:\n first: %s\nsecond: %s", first.Body, second.Body)
	}
}

func TestListEmployeesCacheErrorFallsBack(t *testing.T) {
	client := &fakeEmployees{listResp: &hrv1.ListEmployeesResponse{}}
	store := &fakeStore{
		values: map[string][]byte{},
		getErr: errors.New("redis down"), // cache failure must not break the API
	}
	routes := New(client, store).Routes()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/employees", nil)
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-Cache"); got != "MISS" {
		t.Fatalf("X-Cache = %q, want MISS", got)
	}
	if client.listCalls != 1 {
		t.Fatalf("listCalls = %d, want 1", client.listCalls)
	}
}

func TestCreateEmployeeInvalidatesListCache(t *testing.T) {
	store := &fakeStore{values: map[string][]byte{
		employeesListKey: []byte(`{"employees":[]}`),
	}}
	client := &fakeEmployees{
		createResp: &hrv1.CreateEmployeeResponse{Employee: &hrv1.Employee{Id: "new"}},
	}
	routes := New(client, store).Routes()

	body := `{"first_name":"A","last_name":"B","email":"a@b.c"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/employees", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if store.deletes != 1 {
		t.Fatalf("deletes = %d, want 1", store.deletes)
	}
	if _, ok := store.values[employeesListKey]; ok {
		t.Fatal("list cache key still present after create")
	}
}
