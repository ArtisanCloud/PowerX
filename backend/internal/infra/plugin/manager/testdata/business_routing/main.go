// 此原生插件只由 routing_acceptance 验收构建。每个发布者和版本各有独立可执行文件。
package main

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"
)

var pluginID, version string

type request struct {
	Contract  int       `json:"contract_version"`
	Operation uuid.UUID `json:"operation_uuid"`
	Version   string    `json:"resource_version"`
	Inputs    struct {
		Sample uuid.UUID `json:"sample"`
	} `json:"inputs"`
	Object uuid.UUID `json:"object_uuid,omitempty"`
	ETag   string    `json:"object_version,omitempty"`
}

type samples struct {
	db       *sql.DB
	ledger   *os.File
	token    string
	tenant   string
	revision string
	seedRows int64
}

func (s *samples) handle(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-PowerX-Internal-Token")), []byte(s.token)) != 1 ||
		r.Header.Get("X-Test-Tenant") != s.tenant || r.Header.Get("X-Test-Installation") != s.revision {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var in request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF || in.Contract != 1 || in.Version != version ||
		in.Operation == uuid.Nil || in.Inputs.Sample == uuid.Nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	actor := r.Header.Get("X-Test-Actor")
	id := in.Inputs.Sample.String()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/inspect" {
		var revision string
		err := s.db.QueryRowContext(r.Context(), "SELECT revision FROM samples WHERE tenant=? AND actor=? AND id=?", s.tenant, actor, id).Scan(&revision)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tenant_uuid": s.tenant, "object_uuid": id, "object_version": revision, "allowed": err == nil,
			"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false},
		})
		return
	}
	if in.Object != in.Inputs.Sample || in.ETag == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var value string
	var writes int64
	err := s.db.QueryRowContext(r.Context(), "SELECT progress, total_changes()-? FROM samples WHERE tenant=? AND actor=? AND id=? AND revision=?",
		s.seedRows, s.tenant, actor, id, in.ETag).Scan(&value, &writes)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ref := uuid.NewString()
	// 由插件侧独立计数，先落回执再响应，主进程须逐条核对。
	if err := json.NewEncoder(s.ledger).Encode(map[string]any{
		"plugin": pluginID, "version": version, "installation": s.revision,
		"run": r.Header.Get("X-Test-Run"), "operation": in.Operation, "receipt": ref, "value": value, "writes": writes,
	}); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "tenant_uuid": s.tenant, "object_uuid": id,
		"operation_uuid": in.Operation, "receipt_uuid": ref, "value": value})
}

func run() error {
	bind := os.Getenv("POWERX_HTTP_ADDR")
	parent := os.Getppid()
	s := samples{token: os.Getenv("POWERX_INTERNAL_TOKEN"), tenant: os.Getenv("POWERX_GRPC_UPSTREAM_TENANT_UUID"),
		revision: os.Getenv("POWERX_PLUGIN_INSTALLATION_REVISION")}
	dir := os.Getenv("PX_ROUTING_TEST_ROOT")
	if os.Getenv("PX_ROUTING_TEST_PARENT") != strconv.Itoa(parent) || parent <= 1 || !filepath.IsAbs(dir) ||
		pluginID == "" || pluginID != os.Getenv("POWERX_PLUGIN_ID") || version == "" || version != os.Getenv("POWERX_PLUGIN_VERSION") ||
		os.Getenv("POWERX_PROVIDER_MODE") != "delegated" || s.token == "" || s.tenant == "" || s.revision == "" ||
		bind != "127.0.0.1:"+os.Getenv("PORT") {
		return errors.New("invalid acceptance binding")
	}
	var err error
	s.db, err = sql.Open("sqlite3", ":memory:")
	if err != nil {
		return err
	}
	defer s.db.Close()
	s.db.SetMaxOpenConns(1)
	if _, err := s.db.Exec("CREATE TABLE samples (id TEXT PRIMARY KEY, tenant TEXT, actor TEXT, revision TEXT, progress TEXT)"); err != nil {
		return err
	}
	value := "pending"
	if version == "2.0.0" {
		value = "ready"
	}
	actor := os.Getenv("PX_ROUTING_TEST_ACTOR")
	for _, row := range [][2]string{{os.Getenv("PX_ROUTING_TEST_SAMPLE"), s.tenant}, {os.Getenv("PX_ROUTING_TEST_FOREIGN"), os.Getenv("PX_ROUTING_TEST_OTHER_TENANT")}} {
		if _, err := s.db.Exec("INSERT INTO samples VALUES (?,?,?,?,?)", row[0], row[1], actor, "sample-v1", value); err != nil {
			return err
		}
	}
	// Seal the business database before binding the port. Receipts use a
	// separate file and can never modify the samples being queried.
	if _, err := s.db.Exec("PRAGMA query_only = ON"); err != nil {
		return err
	}
	var readOnly int
	if err := s.db.QueryRow("PRAGMA query_only").Scan(&readOnly); err != nil || readOnly != 1 {
		return errors.New("sample database is writable")
	}
	if err := s.db.QueryRow("SELECT total_changes()").Scan(&s.seedRows); err != nil {
		return err
	}
	s.ledger, err = os.OpenFile(filepath.Join(dir, pluginID+".jsonl"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer s.ledger.Close()
	listener, err := net.Listen("tcp4", bind)
	if err != nil {
		return err
	}
	defer listener.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /inspect", s.handle)
	mux.HandleFunc("POST /status", s.handle)
	server := http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second}
	// 测试进程异常退出或超时也不遗留监听。
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		timeout := time.After(3 * time.Minute)
		for {
			select {
			case <-ticker.C:
				if os.Getppid() == parent {
					continue
				}
			case <-timeout:
			}
			_ = server.Close()
			return
		}
	}()
	return server.Serve(listener)
}

func main() {
	if err := run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		os.Exit(1)
	}
}
