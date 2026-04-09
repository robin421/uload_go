package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func applyTestConfig(cfg AppConfig) func() {
	oldConfig := appConfig
	oldSettings := getVPSSettings()
	appConfig = cfg
	setVPSSettings(normalizeVPSSettings(VPSSettings{
		Host:          cfg.Host,
		Port:          cfg.Port,
		User:          cfg.User,
		Pass:          cfg.Pass,
		WebRoot:       cfg.WebRoot,
		PublicBaseURL: cfg.PublicBaseURL,
	}, cfg))
	return func() {
		appConfig = oldConfig
		setVPSSettings(oldSettings)
	}
}

func TestUploadHandler200(t *testing.T) {
	defer applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www/app1.0.8")
	_ = writer.WriteField("relativePaths", "site/index.html")
	fileWriter, _ := writer.CreateFormFile("files", "ok.html")
	_, _ = io.WriteString(fileWriter, "<html>ok</html>")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Trace-Id", "trace-200")
	rr := httptest.NewRecorder()

	uploadHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp UploadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success=true, got false")
	}
	if resp.FileURL == "" || resp.URL == "" {
		t.Fatalf("expected fileUrl/url, got fileUrl=%q url=%q", resp.FileURL, resp.URL)
	}
	if resp.Count != 1 {
		t.Fatalf("expected count=1, got %d", resp.Count)
	}
	if resp.Queue == nil {
		t.Fatalf("expected queue status")
	}
	if resp.Queue.Success != 1 || resp.Queue.Failed != 0 || resp.Queue.Total != 1 {
		t.Fatalf("unexpected queue: %+v", resp.Queue)
	}
	if len(resp.Items) != 1 || resp.Items[0].Status != "success" {
		t.Fatalf("expected one success item, got %+v", resp.Items)
	}
}

func TestUploadHandler400(t *testing.T) {
	defer applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www/app1.0.8")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Trace-Id", "trace-400")
	rr := httptest.NewRecorder()

	uploadHandler(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp UploadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Success {
		t.Fatalf("expected success=false")
	}
	if resp.Error == "" {
		t.Fatalf("expected error message")
	}
}

func TestUploadHandler500(t *testing.T) {
	defer applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "127.0.0.1",
		Port:          "1",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    false,
		DialTimeout:   time.Second,
	})()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www/app1.0.8")
	_ = writer.WriteField("relativePaths", "site/fail.html")
	fileWriter, _ := writer.CreateFormFile("files", "fail.html")
	_, _ = io.WriteString(fileWriter, "<html>fail</html>")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Trace-Id", "trace-500")
	rr := httptest.NewRecorder()

	uploadHandler(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp UploadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Success {
		t.Fatalf("expected success=false")
	}
	if resp.Error == "" {
		t.Fatalf("expected error message")
	}
}

func TestUploadHandlerFolder200(t *testing.T) {
	defer applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www")
	_ = writer.WriteField("relativePaths", "my-site/index.html")
	_ = writer.WriteField("relativePaths", "my-site/assets/logo.png")
	f1, _ := writer.CreateFormFile("files", "index.html")
	_, _ = io.WriteString(f1, "<html>folder</html>")
	f2, _ := writer.CreateFormFile("files", "logo.png")
	_, _ = io.WriteString(f2, "png")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Trace-Id", "trace-folder")
	rr := httptest.NewRecorder()

	uploadHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp UploadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success=true")
	}
	if resp.Count != 2 {
		t.Fatalf("expected count=2, got %d", resp.Count)
	}
	if resp.Queue == nil {
		t.Fatalf("expected queue status")
	}
	if resp.Queue.Total != 2 || resp.Queue.Success != 2 || resp.Queue.Failed != 0 {
		t.Fatalf("unexpected queue: %+v", resp.Queue)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected two item statuses, got %d", len(resp.Items))
	}
	expectedURL := "http://192.168.3.99/my-site/index.html"
	if resp.FileURL != expectedURL {
		t.Fatalf("expected fileUrl=%q, got %q", expectedURL, resp.FileURL)
	}
}

func TestDirectoryTreeManagementAPI(t *testing.T) {
	oldStore := treeStore
	restoreConfig := applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})
	treeStore = newDirectoryTreeStore()
	defer func() {
		restoreConfig()
		treeStore = oldStore
	}()

	treeStore.AddFile("/var/www", "site/index.html")

	queryReq := httptest.NewRequest(http.MethodGet, "/api/tree?targetDir=%2Fvar%2Fwww", nil)
	queryReq.Header.Set("X-Trace-Id", "trace-tree-query")
	queryRR := httptest.NewRecorder()
	treeQueryHandler(queryRR, queryReq)
	if queryRR.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", queryRR.Code, queryRR.Body.String())
	}
	var queryResp DirectoryTreeResponse
	if err := json.Unmarshal(queryRR.Body.Bytes(), &queryResp); err != nil {
		t.Fatalf("failed to decode query response: %v", err)
	}
	if !queryResp.Success || queryResp.Tree == nil {
		t.Fatalf("expected success tree response")
	}
	if !hasTreePath(*queryResp.Tree, "site/index.html") {
		t.Fatalf("expected file site/index.html in tree")
	}

	createBody := strings.NewReader(`{"targetDir":"/var/www","parentPath":"site","name":"assets"}`)
	createReq := httptest.NewRequest(http.MethodPost, "/api/tree/folder", createBody)
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("X-Trace-Id", "trace-tree-create")
	createRR := httptest.NewRecorder()
	treeCreateFolderHandler(createRR, createReq)
	if createRR.Code != http.StatusOK {
		t.Fatalf("expected 200 create, got %d, body=%s", createRR.Code, createRR.Body.String())
	}
	var createResp DirectoryTreeResponse
	if err := json.Unmarshal(createRR.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("failed to decode create response: %v", err)
	}
	if !createResp.Success || createResp.Tree == nil {
		t.Fatalf("expected create success")
	}
	if !hasTreePath(*createResp.Tree, "site/assets") {
		t.Fatalf("expected folder site/assets after create")
	}

	renameBody := strings.NewReader(`{"targetDir":"/var/www","path":"site/assets","newName":"static"}`)
	renameReq := httptest.NewRequest(http.MethodPost, "/api/tree/rename", renameBody)
	renameReq.Header.Set("Content-Type", "application/json")
	renameReq.Header.Set("X-Trace-Id", "trace-tree-rename")
	renameRR := httptest.NewRecorder()
	treeRenameHandler(renameRR, renameReq)
	if renameRR.Code != http.StatusOK {
		t.Fatalf("expected 200 rename, got %d, body=%s", renameRR.Code, renameRR.Body.String())
	}
	var renameResp DirectoryTreeResponse
	if err := json.Unmarshal(renameRR.Body.Bytes(), &renameResp); err != nil {
		t.Fatalf("failed to decode rename response: %v", err)
	}
	if !renameResp.Success || renameResp.Tree == nil {
		t.Fatalf("expected rename success")
	}
	if hasTreePath(*renameResp.Tree, "site/assets") {
		t.Fatalf("expected old path removed after rename")
	}
	if !hasTreePath(*renameResp.Tree, "site/static") {
		t.Fatalf("expected folder site/static after rename")
	}

	deleteBody := strings.NewReader(`{"targetDir":"/var/www","path":"site/static"}`)
	deleteReq := httptest.NewRequest(http.MethodPost, "/api/tree/delete", deleteBody)
	deleteReq.Header.Set("Content-Type", "application/json")
	deleteReq.Header.Set("X-Trace-Id", "trace-tree-delete")
	deleteRR := httptest.NewRecorder()
	treeDeleteHandler(deleteRR, deleteReq)
	if deleteRR.Code != http.StatusOK {
		t.Fatalf("expected 200 delete, got %d, body=%s", deleteRR.Code, deleteRR.Body.String())
	}
	var deleteResp DirectoryTreeResponse
	if err := json.Unmarshal(deleteRR.Body.Bytes(), &deleteResp); err != nil {
		t.Fatalf("failed to decode delete response: %v", err)
	}
	if !deleteResp.Success || deleteResp.Tree == nil {
		t.Fatalf("expected delete success")
	}
	if hasTreePath(*deleteResp.Tree, "site/static") {
		t.Fatalf("expected folder removed after delete")
	}
}

func TestUploadHandlerUpdatesDirectoryTree(t *testing.T) {
	oldStore := treeStore
	restoreConfig := applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})
	treeStore = newDirectoryTreeStore()
	defer func() {
		restoreConfig()
		treeStore = oldStore
	}()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www")
	_ = writer.WriteField("relativePaths", "portal/index.html")
	f, _ := writer.CreateFormFile("files", "index.html")
	_, _ = io.WriteString(f, "<html>portal</html>")
	_ = writer.Close()

	uploadReq := httptest.NewRequest(http.MethodPost, "/upload", body)
	uploadReq.Header.Set("Content-Type", writer.FormDataContentType())
	uploadReq.Header.Set("X-Trace-Id", "trace-upload-tree")
	uploadRR := httptest.NewRecorder()
	uploadHandler(uploadRR, uploadReq)
	if uploadRR.Code != http.StatusOK {
		t.Fatalf("expected 200 upload, got %d, body=%s", uploadRR.Code, uploadRR.Body.String())
	}

	queryReq := httptest.NewRequest(http.MethodGet, "/api/tree?targetDir=%2Fvar%2Fwww", nil)
	queryReq.Header.Set("X-Trace-Id", "trace-upload-tree-query")
	queryRR := httptest.NewRecorder()
	treeQueryHandler(queryRR, queryReq)
	if queryRR.Code != http.StatusOK {
		t.Fatalf("expected 200 tree query, got %d, body=%s", queryRR.Code, queryRR.Body.String())
	}
	var queryResp DirectoryTreeResponse
	if err := json.Unmarshal(queryRR.Body.Bytes(), &queryResp); err != nil {
		t.Fatalf("failed to decode tree query response: %v", err)
	}
	if !queryResp.Success || queryResp.Tree == nil {
		t.Fatalf("expected tree query success")
	}
	if !hasTreePath(*queryResp.Tree, "portal/index.html") {
		t.Fatalf("expected portal/index.html in directory tree after upload")
	}
}

func TestDirectoryTreeMoveAPI(t *testing.T) {
	oldStore := treeStore
	restoreConfig := applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})
	treeStore = newDirectoryTreeStore()
	defer func() {
		restoreConfig()
		treeStore = oldStore
	}()

	treeStore.AddFile("/var/www", "workspace/a.txt")
	treeStore.AddFile("/var/www", "workspace/b.txt")
	treeStore.AddFile("/var/www", "workspace/c.txt")
	treeStore.CreateFolder("/var/www", "", "archive")

	reorderBody := strings.NewReader(`{"targetDir":"/var/www","path":"workspace/c.txt","destinationPath":"workspace","position":0}`)
	reorderReq := httptest.NewRequest(http.MethodPost, "/api/tree/move", reorderBody)
	reorderReq.Header.Set("Content-Type", "application/json")
	reorderReq.Header.Set("X-Trace-Id", "trace-tree-reorder")
	reorderRR := httptest.NewRecorder()
	treeMoveHandler(reorderRR, reorderReq)
	if reorderRR.Code != http.StatusOK {
		t.Fatalf("expected 200 reorder, got %d, body=%s", reorderRR.Code, reorderRR.Body.String())
	}
	var reorderResp DirectoryTreeResponse
	if err := json.Unmarshal(reorderRR.Body.Bytes(), &reorderResp); err != nil {
		t.Fatalf("failed to decode reorder response: %v", err)
	}
	if !reorderResp.Success || reorderResp.Tree == nil {
		t.Fatalf("expected reorder success")
	}
	if reorderResp.SyncStatus != "synced" {
		t.Fatalf("expected syncStatus=synced, got %q", reorderResp.SyncStatus)
	}
	order := getChildPathsAt(*reorderResp.Tree, "workspace")
	expectedReorder := []string{"workspace/c.txt", "workspace/a.txt", "workspace/b.txt"}
	if strings.Join(order, ",") != strings.Join(expectedReorder, ",") {
		t.Fatalf("unexpected reorder sequence, got=%v expected=%v", order, expectedReorder)
	}

	moveBody := strings.NewReader(`{"targetDir":"/var/www","path":"workspace/b.txt","destinationPath":"archive","position":0}`)
	moveReq := httptest.NewRequest(http.MethodPost, "/api/tree/move", moveBody)
	moveReq.Header.Set("Content-Type", "application/json")
	moveReq.Header.Set("X-Trace-Id", "trace-tree-move")
	moveRR := httptest.NewRecorder()
	treeMoveHandler(moveRR, moveReq)
	if moveRR.Code != http.StatusOK {
		t.Fatalf("expected 200 move, got %d, body=%s", moveRR.Code, moveRR.Body.String())
	}
	var moveResp DirectoryTreeResponse
	if err := json.Unmarshal(moveRR.Body.Bytes(), &moveResp); err != nil {
		t.Fatalf("failed to decode move response: %v", err)
	}
	if !hasTreePath(*moveResp.Tree, "archive/b.txt") {
		t.Fatalf("expected archive/b.txt after move")
	}
	if hasTreePath(*moveResp.Tree, "workspace/b.txt") {
		t.Fatalf("expected workspace/b.txt removed after move")
	}

	illegalMoveBody := strings.NewReader(`{"targetDir":"/var/www","path":"workspace","destinationPath":"workspace/a.txt","position":0}`)
	illegalMoveReq := httptest.NewRequest(http.MethodPost, "/api/tree/move", illegalMoveBody)
	illegalMoveReq.Header.Set("Content-Type", "application/json")
	illegalMoveReq.Header.Set("X-Trace-Id", "trace-tree-illegal")
	illegalMoveRR := httptest.NewRecorder()
	treeMoveHandler(illegalMoveRR, illegalMoveReq)
	if illegalMoveRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 illegal move, got %d, body=%s", illegalMoveRR.Code, illegalMoveRR.Body.String())
	}
	var illegalMoveResp DirectoryTreeResponse
	if err := json.Unmarshal(illegalMoveRR.Body.Bytes(), &illegalMoveResp); err != nil {
		t.Fatalf("failed to decode illegal move response: %v", err)
	}
	if illegalMoveResp.TraceID == "" {
		t.Fatalf("expected traceId in illegal move response")
	}
	if illegalMoveResp.SyncStatus != "failed" {
		t.Fatalf("expected syncStatus=failed, got %q", illegalMoveResp.SyncStatus)
	}
}

func TestUploadHandlerNormalizesRelativePaths(t *testing.T) {
	defer applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("targetDir", "/var/www")
	_ = writer.WriteField("relativePaths", "../site\\index.html")
	_ = writer.WriteField("relativePaths", "assets/../assets/app.js")
	f1, _ := writer.CreateFormFile("files", "index.html")
	_, _ = io.WriteString(f1, "<html>normalized</html>")
	f2, _ := writer.CreateFormFile("files", "app.js")
	_, _ = io.WriteString(f2, "console.log('ok')")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Trace-Id", "trace-normalize")
	rr := httptest.NewRecorder()

	uploadHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp UploadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success=true")
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected two item statuses, got %d", len(resp.Items))
	}
	if resp.Items[0].RelativePath != "site/index.html" {
		t.Fatalf("expected normalized path site/index.html, got %q", resp.Items[0].RelativePath)
	}
	if resp.Items[1].RelativePath != "assets/app.js" {
		t.Fatalf("expected normalized path assets/app.js, got %q", resp.Items[1].RelativePath)
	}
	if resp.FileURL != "http://192.168.3.99/site/index.html" {
		t.Fatalf("unexpected fileUrl: %q", resp.FileURL)
	}
}

func TestDirectoryTreeCreateFolderDuplicateName(t *testing.T) {
	oldStore := treeStore
	restoreConfig := applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})
	treeStore = newDirectoryTreeStore()
	defer func() {
		restoreConfig()
		treeStore = oldStore
	}()

	treeStore.AddFile("/var/www", "site/index.html")
	if err := treeStore.CreateFolder("/var/www", "site", "assets"); err != nil {
		t.Fatalf("failed to prepare folder: %v", err)
	}

	body := strings.NewReader(`{"targetDir":"/var/www","parentPath":"site","name":"assets"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/tree/folder", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Trace-Id", "trace-folder-duplicate")
	rr := httptest.NewRecorder()
	treeCreateFolderHandler(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 duplicate folder, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp DirectoryTreeResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Success {
		t.Fatalf("expected success=false")
	}
	if resp.SyncStatus != "failed" {
		t.Fatalf("expected syncStatus=failed, got %q", resp.SyncStatus)
	}
	if resp.TraceID == "" {
		t.Fatalf("expected traceId in failure response")
	}
}

func TestDirectoryTreeMoveConflictDuplicateName(t *testing.T) {
	oldStore := treeStore
	restoreConfig := applyTestConfig(AppConfig{
		Version:       "test",
		Host:          "192.168.3.99",
		Port:          "22",
		User:          "root",
		Pass:          "test",
		ListenAddr:    ":8080",
		WebRoot:       "/var/www",
		PublicBaseURL: "http://192.168.3.99",
		MaxUploadMB:   256,
		MockUpload:    true,
		DialTimeout:   time.Second,
	})
	treeStore = newDirectoryTreeStore()
	defer func() {
		restoreConfig()
		treeStore = oldStore
	}()

	treeStore.AddFile("/var/www", "workspace/logo.png")
	treeStore.CreateFolder("/var/www", "", "archive")
	treeStore.AddFile("/var/www", "archive/logo.png")

	body := strings.NewReader(`{"targetDir":"/var/www","path":"workspace/logo.png","destinationPath":"archive","position":0}`)
	req := httptest.NewRequest(http.MethodPost, "/api/tree/move", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Trace-Id", "trace-move-duplicate")
	rr := httptest.NewRecorder()
	treeMoveHandler(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 duplicate move, got %d, body=%s", rr.Code, rr.Body.String())
	}

	var resp DirectoryTreeResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Success {
		t.Fatalf("expected success=false")
	}
	if resp.SyncStatus != "failed" {
		t.Fatalf("expected syncStatus=failed, got %q", resp.SyncStatus)
	}
	if !strings.Contains(resp.Error, "同名") {
		t.Fatalf("expected duplicate-name error, got %q", resp.Error)
	}
}

func TestFileBrowserHandlerSortAndMetadata(t *testing.T) {
	tempDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tempDir, "b.txt"), []byte("22"), 0644); err != nil {
		t.Fatalf("write b.txt failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "a.txt"), []byte("1"), 0644); err != nil {
		t.Fatalf("write a.txt failed: %v", err)
	}
	if err := os.Mkdir(filepath.Join(tempDir, "assets"), 0755); err != nil {
		t.Fatalf("mkdir assets failed: %v", err)
	}
	restoreConfig := applyTestConfig(AppConfig{WebRoot: tempDir})
	defer restoreConfig()

	req := httptest.NewRequest(http.MethodGet, "/api/files?targetDir="+urlEncode(tempDir)+"&sortBy=name&order=asc", nil)
	req.Header.Set("X-Trace-Id", "trace-files-name")
	rr := httptest.NewRecorder()
	fileBrowserHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", rr.Code, rr.Body.String())
	}
	var resp FileBrowserResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success=true")
	}
	if len(resp.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(resp.Items))
	}
	if resp.Items[0].Name != "a.txt" || resp.Items[1].Name != "assets" || resp.Items[2].Name != "b.txt" {
		t.Fatalf("unexpected name sort order: %+v", resp.Items)
	}
	if resp.Items[1].Type != "folder" {
		t.Fatalf("expected folder type, got %q", resp.Items[1].Type)
	}
	if resp.Items[0].Icon == "" || resp.Items[0].ModifiedAt == "" || resp.Items[0].Path == "" {
		t.Fatalf("expected metadata fields populated, got %+v", resp.Items[0])
	}

	reqSize := httptest.NewRequest(http.MethodGet, "/api/files?targetDir="+urlEncode(tempDir)+"&sortBy=size&order=desc", nil)
	reqSize.Header.Set("X-Trace-Id", "trace-files-size")
	rrSize := httptest.NewRecorder()
	fileBrowserHandler(rrSize, reqSize)
	if rrSize.Code != http.StatusOK {
		t.Fatalf("expected 200 size sort, got %d, body=%s", rrSize.Code, rrSize.Body.String())
	}
	var respSize FileBrowserResponse
	if err := json.Unmarshal(rrSize.Body.Bytes(), &respSize); err != nil {
		t.Fatalf("decode size response failed: %v", err)
	}
	if len(respSize.Items) != 3 {
		t.Fatalf("expected 3 items in size sort, got %d", len(respSize.Items))
	}
	if respSize.Items[0].Name != "assets" || respSize.Items[1].Name != "b.txt" || respSize.Items[2].Name != "a.txt" {
		t.Fatalf("unexpected size sort order: %+v", respSize.Items)
	}
}

func TestFileBrowserHandlerEmptyAndPermission(t *testing.T) {
	tempDir := t.TempDir()
	restoreConfig := applyTestConfig(AppConfig{WebRoot: tempDir})
	defer restoreConfig()

	req := httptest.NewRequest(http.MethodGet, "/api/files?targetDir="+urlEncode(tempDir), nil)
	rr := httptest.NewRecorder()
	fileBrowserHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 empty dir, got %d, body=%s", rr.Code, rr.Body.String())
	}
	var resp FileBrowserResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode empty response failed: %v", err)
	}
	if !resp.Success || len(resp.Items) != 0 {
		t.Fatalf("expected empty success response, got %+v", resp)
	}
	if resp.Message == "" {
		t.Fatalf("expected empty-dir message")
	}

	if runtime.GOOS != "windows" {
		protectedDir := filepath.Join(tempDir, "protected")
		if err := os.Mkdir(protectedDir, 0700); err != nil {
			t.Fatalf("mkdir protected failed: %v", err)
		}
		if err := os.Chmod(protectedDir, 0000); err != nil {
			t.Fatalf("chmod protected failed: %v", err)
		}
		defer os.Chmod(protectedDir, 0700)
		reqDenied := httptest.NewRequest(http.MethodGet, "/api/files?targetDir="+urlEncode(protectedDir), nil)
		rrDenied := httptest.NewRecorder()
		fileBrowserHandler(rrDenied, reqDenied)
		if rrDenied.Code != http.StatusForbidden {
			t.Fatalf("expected 403 permission denied, got %d, body=%s", rrDenied.Code, rrDenied.Body.String())
		}
	}
}

func TestScanDirectoryEntriesSnapshotChanges(t *testing.T) {
	tempDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tempDir, "first.txt"), []byte("first"), 0644); err != nil {
		t.Fatalf("write first.txt failed: %v", err)
	}
	_, snapshot1, err := scanDirectoryEntries(tempDir, "name", "asc")
	if err != nil {
		t.Fatalf("scan directory failed: %v", err)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(tempDir, "second.txt"), []byte("second"), 0644); err != nil {
		t.Fatalf("write second.txt failed: %v", err)
	}
	_, snapshot2, err := scanDirectoryEntries(tempDir, "name", "asc")
	if err != nil {
		t.Fatalf("scan directory second failed: %v", err)
	}
	if snapshot1 == snapshot2 {
		t.Fatalf("expected snapshot change after filesystem update")
	}
}

func urlEncode(raw string) string {
	return url.QueryEscape(raw)
}

func hasTreePath(node DirectoryTreeNode, targetPath string) bool {
	if node.Path == targetPath {
		return true
	}
	for _, child := range node.Children {
		if hasTreePath(child, targetPath) {
			return true
		}
	}
	return false
}

func getChildPathsAt(node DirectoryTreeNode, parentPath string) []string {
	target := findTreeNodeByPath(node, parentPath)
	if target == nil {
		return []string{}
	}
	paths := make([]string, 0, len(target.Children))
	for _, child := range target.Children {
		paths = append(paths, child.Path)
	}
	return paths
}

func findTreeNodeByPath(node DirectoryTreeNode, targetPath string) *DirectoryTreeNode {
	if node.Path == targetPath {
		copyNode := node
		return &copyNode
	}
	for _, child := range node.Children {
		found := findTreeNodeByPath(child, targetPath)
		if found != nil {
			return found
		}
	}
	return nil
}
