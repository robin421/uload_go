package main

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

//go:embed index.html
var indexHTML string

const AppVersion = "v0.6.0"

type PageData struct {
	Version       string
	ServerMode    string
	Host          string
	Port          string
	User          string
	Pass          string
	WebRoot       string
	PublicBaseURL string
}

type AppConfig struct {
	Version       string
	Host          string
	Port          string
	User          string
	Pass          string
	ListenAddr    string
	WebRoot       string
	PublicBaseURL string
	MaxUploadMB   int64
	MockUpload    bool
	DialTimeout   time.Duration
}

type VPSSettings struct {
	ServerMode    string `json:"serverMode"`
	Host          string `json:"host"`
	Port          string `json:"port"`
	User          string `json:"user"`
	Pass          string `json:"pass"`
	WebRoot       string `json:"webRoot"`
	PublicBaseURL string `json:"publicBaseURL"`
}

type SettingsResponse struct {
	Success   bool        `json:"success"`
	Message   string      `json:"message,omitempty"`
	Error     string      `json:"error,omitempty"`
	Settings  VPSSettings `json:"settings"`
	TraceID   string      `json:"traceId"`
	Timestamp string      `json:"timestamp"`
}

type UploadResponse struct {
	Success   bool               `json:"success"`
	Message   string             `json:"message,omitempty"`
	Error     string             `json:"error,omitempty"`
	URL       string             `json:"url,omitempty"`
	FileURL   string             `json:"fileUrl,omitempty"`
	Count     int                `json:"count,omitempty"`
	Queue     *UploadQueueStatus `json:"queue,omitempty"`
	Items     []UploadItemStatus `json:"items,omitempty"`
	TraceID   string             `json:"traceId"`
	Timestamp string             `json:"timestamp"`
}

type UploadQueueStatus struct {
	Total     int    `json:"total"`
	Queued    int    `json:"queued"`
	Uploading int    `json:"uploading"`
	Success   int    `json:"success"`
	Failed    int    `json:"failed"`
	State     string `json:"state"`
}

type UploadItemStatus struct {
	RelativePath string `json:"relativePath"`
	FileName     string `json:"fileName"`
	RemotePath   string `json:"remotePath,omitempty"`
	Status       string `json:"status"`
	Message      string `json:"message,omitempty"`
	Size         int64  `json:"size,omitempty"`
}

type DirectoryTreeResponse struct {
	Success    bool               `json:"success"`
	Message    string             `json:"message,omitempty"`
	Error      string             `json:"error,omitempty"`
	Tree       *DirectoryTreeNode `json:"tree,omitempty"`
	SyncStatus string             `json:"syncStatus,omitempty"`
	TraceID    string             `json:"traceId"`
	Timestamp  string             `json:"timestamp"`
}

type FileBrowserResponse struct {
	Success   bool              `json:"success"`
	Message   string            `json:"message,omitempty"`
	Error     string            `json:"error,omitempty"`
	RootDir   string            `json:"rootDir,omitempty"`
	SortBy    string            `json:"sortBy,omitempty"`
	Order     string            `json:"order,omitempty"`
	Snapshot  string            `json:"snapshot,omitempty"`
	Items     []FileBrowserItem `json:"items,omitempty"`
	TraceID   string            `json:"traceId"`
	Timestamp string            `json:"timestamp"`
}

type FileBrowserItem struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
	Path       string `json:"path"`
	Icon       string `json:"icon"`
}

type DirectoryTreeNode struct {
	Name     string              `json:"name"`
	Path     string              `json:"path"`
	Type     string              `json:"type"`
	Children []DirectoryTreeNode `json:"children,omitempty"`
}

type DirectoryTreeMutationRequest struct {
	TargetDir       string `json:"targetDir"`
	ParentPath      string `json:"parentPath,omitempty"`
	Path            string `json:"path,omitempty"`
	DestinationPath string `json:"destinationPath,omitempty"`
	Position        *int   `json:"position,omitempty"`
	Name            string `json:"name,omitempty"`
	NewName         string `json:"newName,omitempty"`
}

type directoryTreeStore struct {
	mu    sync.RWMutex
	roots map[string]*directoryTreeInternalNode
}

type directoryTreeInternalNode struct {
	name     string
	nodeType string
	children map[string]*directoryTreeInternalNode
	order    []string
}

var appConfig = loadConfig()
var vpsSettings = loadVPSSettings(appConfig)
var settingsMu sync.RWMutex
var treeStore = newDirectoryTreeStore()

func main() {
	http.HandleFunc("/", indexHandler)
	http.HandleFunc("/upload", uploadHandler)
	http.HandleFunc("/api/tree", treeQueryHandler)
	http.HandleFunc("/api/tree/folder", treeCreateFolderHandler)
	http.HandleFunc("/api/tree/rename", treeRenameHandler)
	http.HandleFunc("/api/tree/delete", treeDeleteHandler)
	http.HandleFunc("/api/tree/move", treeMoveHandler)
	http.HandleFunc("/api/files", fileBrowserHandler)
	http.HandleFunc("/api/settings", settingsHandler)

	fmt.Printf("uload_go [%s] 启动成功\n", appConfig.Version)
	fmt.Printf("请在浏览器中打开: http://localhost%s\n", appConfig.ListenAddr)
	log.Fatal(http.ListenAndServe(appConfig.ListenAddr, nil))
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	tmpl, err := template.New("index").Parse(indexHTML)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := PageData{
		Version:       appConfig.Version,
		ServerMode:    getVPSSettings().ServerMode,
		Host:          getVPSSettings().Host,
		Port:          getVPSSettings().Port,
		User:          getVPSSettings().User,
		Pass:          getVPSSettings().Pass,
		WebRoot:       getVPSSettings().WebRoot,
		PublicBaseURL: getVPSSettings().PublicBaseURL,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl.Execute(w, data)
}

func settingsHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet {
		writeJSONPayload(w, http.StatusOK, SettingsResponse{
			Success:   true,
			Settings:  getVPSSettings(),
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeJSONPayload(w, http.StatusMethodNotAllowed, SettingsResponse{
			Success:   false,
			Error:     "Method not allowed",
			Settings:  getVPSSettings(),
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	var incoming VPSSettings
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		writeJSONPayload(w, http.StatusBadRequest, SettingsResponse{
			Success:   false,
			Error:     "请求参数格式错误",
			Settings:  getVPSSettings(),
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	next := normalizeVPSSettings(incoming, appConfig)
	if err := saveVPSSettings(next); err != nil {
		writeJSONPayload(w, http.StatusInternalServerError, SettingsResponse{
			Success:   false,
			Error:     fmt.Sprintf("保存设置失败: %v", err),
			Settings:  getVPSSettings(),
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	setVPSSettings(next)
	writeJSONPayload(w, http.StatusOK, SettingsResponse{
		Success:   true,
		Message:   "设置已自动保存",
		Settings:  next,
		TraceID:   traceID,
		Timestamp: now,
	})
}

func uploadHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	userID := r.Header.Get("X-User-Id")
	if userID == "" {
		userID = "anonymous"
	}
	now := time.Now().UTC().Format(time.RFC3339)

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, UploadResponse{
			Success:   false,
			Error:     "Method not allowed",
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}

	defer func() {
		if rec := recover(); rec != nil {
			logEvent("upload_panic", map[string]any{
				"traceId":   traceID,
				"userId":    userID,
				"timestamp": time.Now().UTC().Format(time.RFC3339),
				"panic":     fmt.Sprintf("%v", rec),
			})
			writeJSON(w, http.StatusInternalServerError, UploadResponse{
				Success:   false,
				Error:     "服务器异常，请稍后重试",
				TraceID:   traceID,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}()

	err := r.ParseMultipartForm(appConfig.MaxUploadMB << 20)
	if err != nil {
		logEvent("pre_upload_failed", map[string]any{
			"traceId":   traceID,
			"userId":    userID,
			"timestamp": now,
			"error":     err.Error(),
		})
		writeJSON(w, http.StatusBadRequest, UploadResponse{
			Success:   false,
			Error:     fmt.Sprintf("解析表单失败: %v", err),
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}

	targetDir := r.FormValue("targetDir")
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}

	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		logEvent("pre_upload_failed", map[string]any{
			"traceId":   traceID,
			"userId":    userID,
			"timestamp": now,
			"error":     "未选择任何文件",
		})
		writeJSON(w, http.StatusBadRequest, UploadResponse{
			Success:   false,
			Error:     "请先选择文件或文件夹",
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	relativePaths := r.MultipartForm.Value["relativePaths"]
	if len(relativePaths) != len(files) {
		relativePaths = make([]string, 0, len(files))
		for _, f := range files {
			relativePaths = append(relativePaths, f.Filename)
		}
	}

	logEvent("pre_upload", map[string]any{
		"traceId":   traceID,
		"userId":    userID,
		"fileName":  files[0].Filename,
		"fileCount": len(files),
		"timestamp": now,
		"targetDir": targetDir,
	})

	uploadedPaths, uploadedRelativePaths, itemStatuses, err := uploadFilesToTarget(files, relativePaths, targetDir)
	if err != nil {
		queueStatus := buildQueueStatus(len(files), itemStatuses, "failed")
		logEvent("post_upload_failed", map[string]any{
			"traceId":   traceID,
			"userId":    userID,
			"fileName":  files[0].Filename,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
			"error":     err.Error(),
		})
		writeJSON(w, http.StatusInternalServerError, UploadResponse{
			Success:   false,
			Error:     fmt.Sprintf("上传失败: %v", err),
			Queue:     queueStatus,
			Items:     itemStatuses,
			TraceID:   traceID,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		})
		return
	}

	finalRelativePath := pickPrimaryRelativePath(uploadedRelativePaths)
	current := getVPSSettings()
	finalURL := buildPublicURL(current.PublicBaseURL, current.WebRoot, targetDir, finalRelativePath)
	queueStatus := buildQueueStatus(len(files), itemStatuses, "completed")
	for _, rel := range uploadedRelativePaths {
		treeStore.AddFile(targetDir, rel)
	}
	logEvent("post_upload", map[string]any{
		"traceId":    traceID,
		"userId":     userID,
		"fileName":   files[0].Filename,
		"fileCount":  len(uploadedPaths),
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"remotePath": uploadedPaths[0],
		"fileUrl":    finalURL,
	})
	logEvent("callback", map[string]any{
		"traceId":    traceID,
		"userId":     userID,
		"fileName":   files[0].Filename,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"callback":   "not_configured",
		"queueState": queueStatus.State,
	})

	writeJSON(w, http.StatusOK, UploadResponse{
		Success:   true,
		Message:   fmt.Sprintf("成功部署 %d 个文件到%s目录: %s", len(uploadedPaths), map[bool]string{true: "本机", false: "服务器"}[isLocalServerMode()], targetDir),
		URL:       finalURL,
		FileURL:   finalURL,
		Count:     len(uploadedPaths),
		Queue:     queueStatus,
		Items:     itemStatuses,
		TraceID:   traceID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
}

func uploadToTarget(file io.Reader, remotePath string, client *sftp.Client) (string, error) {
	if appConfig.MockUpload {
		return remotePath, nil
	}
	if err := client.MkdirAll(path.Dir(remotePath)); err != nil {
		return "", err
	}
	dstFile, err := client.Create(remotePath)
	if err != nil {
		return "", err
	}
	defer dstFile.Close()
	if err = dstFile.Chmod(0644); err != nil {
		return "", err
	}
	_, err = io.Copy(dstFile, file)
	if err != nil {
		return "", err
	}
	return remotePath, nil
}

func uploadToLocalTarget(file io.Reader, localPath string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return "", err
	}
	dstFile, err := os.Create(localPath)
	if err != nil {
		return "", err
	}
	defer dstFile.Close()
	if err = dstFile.Chmod(0644); err != nil {
		return "", err
	}
	_, err = io.Copy(dstFile, file)
	if err != nil {
		return "", err
	}
	return localPath, nil
}

func uploadFilesToLocalTarget(files []*multipart.FileHeader, relativePaths []string, targetDir string) ([]string, []string, []UploadItemStatus, error) {
	uploadedPaths := make([]string, 0, len(files))
	normalizedRelativePaths := make([]string, 0, len(files))
	itemStatuses := make([]UploadItemStatus, 0, len(files))
	for i, header := range files {
		rel := normalizeRelativePath(relativePaths[i], header.Filename)
		localPath := filepath.Join(targetDir, filepath.FromSlash(rel))
		src, openErr := header.Open()
		if openErr != nil {
			itemStatuses = append(itemStatuses, UploadItemStatus{
				RelativePath: rel,
				FileName:     header.Filename,
				RemotePath:   filepath.ToSlash(localPath),
				Status:       "failed",
				Message:      openErr.Error(),
				Size:         header.Size,
			})
			return uploadedPaths, normalizedRelativePaths, itemStatuses, openErr
		}
		_, uploadErr := uploadToLocalTarget(src, localPath)
		_ = src.Close()
		if uploadErr != nil {
			itemStatuses = append(itemStatuses, UploadItemStatus{
				RelativePath: rel,
				FileName:     header.Filename,
				RemotePath:   filepath.ToSlash(localPath),
				Status:       "failed",
				Message:      uploadErr.Error(),
				Size:         header.Size,
			})
			return uploadedPaths, normalizedRelativePaths, itemStatuses, uploadErr
		}
		uploadedPaths = append(uploadedPaths, filepath.ToSlash(localPath))
		normalizedRelativePaths = append(normalizedRelativePaths, rel)
		itemStatuses = append(itemStatuses, UploadItemStatus{
			RelativePath: rel,
			FileName:     header.Filename,
			RemotePath:   filepath.ToSlash(localPath),
			Status:       "success",
			Size:         header.Size,
		})
	}
	return uploadedPaths, normalizedRelativePaths, itemStatuses, nil
}

func uploadFilesToTarget(files []*multipart.FileHeader, relativePaths []string, targetDir string) ([]string, []string, []UploadItemStatus, error) {
	uploadedPaths := make([]string, 0, len(files))
	normalizedRelativePaths := make([]string, 0, len(files))
	itemStatuses := make([]UploadItemStatus, 0, len(files))
	if appConfig.MockUpload {
		for i := range files {
			rel := normalizeRelativePath(relativePaths[i], files[i].Filename)
			remotePath := path.Join(targetDir, rel)
			uploadedPaths = append(uploadedPaths, remotePath)
			normalizedRelativePaths = append(normalizedRelativePaths, rel)
			itemStatuses = append(itemStatuses, UploadItemStatus{
				RelativePath: rel,
				FileName:     files[i].Filename,
				RemotePath:   remotePath,
				Status:       "success",
				Size:         files[i].Size,
			})
		}
		return uploadedPaths, normalizedRelativePaths, itemStatuses, nil
	}
	if isLocalServerMode() {
		return uploadFilesToLocalTarget(files, relativePaths, targetDir)
	}
	client, conn, err := newSFTPClient()
	if err != nil {
		return nil, nil, nil, err
	}
	defer conn.Close()
	defer client.Close()
	for i, header := range files {
		rel := normalizeRelativePath(relativePaths[i], header.Filename)
		remotePath := path.Join(targetDir, rel)
		src, openErr := header.Open()
		if openErr != nil {
			itemStatuses = append(itemStatuses, UploadItemStatus{
				RelativePath: rel,
				FileName:     header.Filename,
				RemotePath:   remotePath,
				Status:       "failed",
				Message:      openErr.Error(),
				Size:         header.Size,
			})
			return uploadedPaths, normalizedRelativePaths, itemStatuses, openErr
		}
		_, uploadErr := uploadToTarget(src, remotePath, client)
		_ = src.Close()
		if uploadErr != nil {
			itemStatuses = append(itemStatuses, UploadItemStatus{
				RelativePath: rel,
				FileName:     header.Filename,
				RemotePath:   remotePath,
				Status:       "failed",
				Message:      uploadErr.Error(),
				Size:         header.Size,
			})
			return uploadedPaths, normalizedRelativePaths, itemStatuses, uploadErr
		}
		uploadedPaths = append(uploadedPaths, remotePath)
		normalizedRelativePaths = append(normalizedRelativePaths, rel)
		itemStatuses = append(itemStatuses, UploadItemStatus{
			RelativePath: rel,
			FileName:     header.Filename,
			RemotePath:   remotePath,
			Status:       "success",
			Size:         header.Size,
		})
	}
	return uploadedPaths, normalizedRelativePaths, itemStatuses, nil
}

func buildQueueStatus(total int, items []UploadItemStatus, state string) *UploadQueueStatus {
	queue := &UploadQueueStatus{
		Total: total,
		State: state,
	}
	for _, item := range items {
		if item.Status == "success" {
			queue.Success++
			continue
		}
		if item.Status == "failed" {
			queue.Failed++
		}
	}
	remaining := total - queue.Success - queue.Failed
	if remaining > 0 {
		queue.Queued = remaining
	}
	if queue.Failed > 0 && queue.State == "" {
		queue.State = "failed"
	}
	if queue.Failed == 0 && queue.Success == total && queue.State == "" {
		queue.State = "completed"
	}
	if queue.State == "" {
		queue.State = "processing"
	}
	return queue
}

func treeQueryHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSONPayload(w, http.StatusMethodNotAllowed, DirectoryTreeResponse{
			Success:   false,
			Error:     "Method not allowed",
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	targetDir := strings.TrimSpace(r.URL.Query().Get("targetDir"))
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}
	tree, err := loadDirectoryTree(targetDir)
	if err != nil {
		msg := fmt.Sprintf("读取目录树失败: %v", err)
		code := http.StatusInternalServerError
		lowerErr := strings.ToLower(err.Error())
		if errors.Is(err, os.ErrPermission) || strings.Contains(lowerErr, "permission denied") {
			msg = "读取目录树失败: 目录权限不足"
			code = http.StatusForbidden
		}
		if errors.Is(err, os.ErrNotExist) || strings.Contains(lowerErr, "no such file") {
			msg = "读取目录树失败: 目录不存在"
			code = http.StatusNotFound
		}
		writeJSONPayload(w, code, DirectoryTreeResponse{
			Success:   false,
			Error:     msg,
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
		Success:   true,
		Tree:      &tree,
		TraceID:   traceID,
		Timestamp: now,
	})
}

func treeCreateFolderHandler(w http.ResponseWriter, r *http.Request) {
	if !appConfig.MockUpload && !isLocalServerMode() {
		remoteTreeMutationHandler(w, r, func(client *sftp.Client, req DirectoryTreeMutationRequest) error {
			parentPath, err := resolveRemoteAbsolutePath(req.TargetDir, req.ParentPath)
			if err != nil {
				return err
			}
			parentInfo, err := client.Stat(parentPath)
			if err != nil {
				return err
			}
			if !parentInfo.IsDir() {
				return fmt.Errorf("父节点不是目录")
			}
			folderName, err := normalizeNodeName(req.Name)
			if err != nil {
				return err
			}
			targetPath := path.Join(parentPath, folderName)
			if _, err := client.Stat(targetPath); err == nil {
				return fmt.Errorf("同名节点已存在")
			}
			if err := client.Mkdir(targetPath); err != nil {
				return err
			}
			return nil
		}, "新建文件夹成功")
		return
	}
	if !appConfig.MockUpload && isLocalServerMode() {
		localTreeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
			parentPath, err := resolveLocalAbsolutePath(req.TargetDir, req.ParentPath)
			if err != nil {
				return err
			}
			parentInfo, err := os.Stat(parentPath)
			if err != nil {
				return err
			}
			if !parentInfo.IsDir() {
				return fmt.Errorf("父节点不是目录")
			}
			folderName, err := normalizeNodeName(req.Name)
			if err != nil {
				return err
			}
			targetPath := filepath.Join(parentPath, folderName)
			if _, err := os.Stat(targetPath); err == nil {
				return fmt.Errorf("同名节点已存在")
			}
			return os.Mkdir(targetPath, 0755)
		}, "新建文件夹成功")
		return
	}
	treeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
		targetDir := strings.TrimSpace(req.TargetDir)
		if targetDir == "" {
			targetDir = getVPSSettings().WebRoot
		}
		return treeStore.CreateFolder(targetDir, req.ParentPath, req.Name)
	}, "新建文件夹成功")
}

func treeRenameHandler(w http.ResponseWriter, r *http.Request) {
	if !appConfig.MockUpload && !isLocalServerMode() {
		remoteTreeMutationHandler(w, r, func(client *sftp.Client, req DirectoryTreeMutationRequest) error {
			sourcePath, err := resolveRemoteAbsolutePath(req.TargetDir, req.Path)
			if err != nil {
				return err
			}
			relativeSource, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativeSource == "" {
				return fmt.Errorf("根节点不支持重命名")
			}
			newName, err := normalizeNodeName(req.NewName)
			if err != nil {
				return err
			}
			parent := path.Dir(relativeSource)
			targetRelative := newName
			if parent != "." {
				targetRelative = path.Join(parent, newName)
			}
			targetPath, err := resolveRemoteAbsolutePath(req.TargetDir, targetRelative)
			if err != nil {
				return err
			}
			if _, err := client.Stat(targetPath); err == nil {
				return fmt.Errorf("同名节点已存在")
			}
			if err := client.Rename(sourcePath, targetPath); err != nil {
				return err
			}
			return nil
		}, "重命名成功")
		return
	}
	if !appConfig.MockUpload && isLocalServerMode() {
		localTreeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
			sourcePath, err := resolveLocalAbsolutePath(req.TargetDir, req.Path)
			if err != nil {
				return err
			}
			relativeSource, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativeSource == "" {
				return fmt.Errorf("根节点不支持重命名")
			}
			newName, err := normalizeNodeName(req.NewName)
			if err != nil {
				return err
			}
			parent := path.Dir(relativeSource)
			targetRelative := newName
			if parent != "." {
				targetRelative = path.Join(parent, newName)
			}
			targetPath, err := resolveLocalAbsolutePath(req.TargetDir, targetRelative)
			if err != nil {
				return err
			}
			if _, err := os.Stat(targetPath); err == nil {
				return fmt.Errorf("同名节点已存在")
			}
			return os.Rename(sourcePath, targetPath)
		}, "重命名成功")
		return
	}
	treeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
		targetDir := strings.TrimSpace(req.TargetDir)
		if targetDir == "" {
			targetDir = getVPSSettings().WebRoot
		}
		return treeStore.RenameNode(targetDir, req.Path, req.NewName)
	}, "重命名成功")
}

func treeDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if !appConfig.MockUpload && !isLocalServerMode() {
		remoteTreeMutationHandler(w, r, func(client *sftp.Client, req DirectoryTreeMutationRequest) error {
			relativePath, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativePath == "" {
				return fmt.Errorf("根节点不支持删除")
			}
			targetPath, err := resolveRemoteAbsolutePath(req.TargetDir, relativePath)
			if err != nil {
				return err
			}
			return removeRemotePathRecursive(client, targetPath)
		}, "删除成功")
		return
	}
	if !appConfig.MockUpload && isLocalServerMode() {
		localTreeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
			relativePath, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativePath == "" {
				return fmt.Errorf("根节点不支持删除")
			}
			targetPath, err := resolveLocalAbsolutePath(req.TargetDir, relativePath)
			if err != nil {
				return err
			}
			return os.RemoveAll(targetPath)
		}, "删除成功")
		return
	}
	treeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
		targetDir := strings.TrimSpace(req.TargetDir)
		if targetDir == "" {
			targetDir = getVPSSettings().WebRoot
		}
		return treeStore.DeleteNode(targetDir, req.Path)
	}, "删除成功")
}

func treeMoveHandler(w http.ResponseWriter, r *http.Request) {
	if !appConfig.MockUpload && !isLocalServerMode() {
		remoteTreeMutationHandler(w, r, func(client *sftp.Client, req DirectoryTreeMutationRequest) error {
			relativeSource, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativeSource == "" {
				return fmt.Errorf("根节点不支持移动")
			}
			relativeDestination, err := normalizeRelativeTreeForMutation(req.DestinationPath)
			if err != nil {
				return err
			}
			if relativeDestination == relativeSource || strings.HasPrefix(relativeDestination, relativeSource+"/") {
				return fmt.Errorf("不能移动到当前节点或其子节点下")
			}
			sourcePath, err := resolveRemoteAbsolutePath(req.TargetDir, relativeSource)
			if err != nil {
				return err
			}
			destinationPath, err := resolveRemoteAbsolutePath(req.TargetDir, relativeDestination)
			if err != nil {
				return err
			}
			destinationInfo, err := client.Stat(destinationPath)
			if err != nil {
				return err
			}
			if !destinationInfo.IsDir() {
				return fmt.Errorf("目标节点不是目录")
			}
			sourceBase := path.Base(sourcePath)
			nextPath := path.Join(destinationPath, sourceBase)
			if nextPath == sourcePath {
				return nil
			}
			if _, err := client.Stat(nextPath); err == nil {
				return fmt.Errorf("目标目录存在同名节点")
			}
			if err := client.Rename(sourcePath, nextPath); err != nil {
				return err
			}
			return nil
		}, "目录结构已同步")
		return
	}
	if !appConfig.MockUpload && isLocalServerMode() {
		localTreeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
			relativeSource, err := normalizeRelativeTreeForMutation(req.Path)
			if err != nil {
				return err
			}
			if relativeSource == "" {
				return fmt.Errorf("根节点不支持移动")
			}
			relativeDestination, err := normalizeRelativeTreeForMutation(req.DestinationPath)
			if err != nil {
				return err
			}
			if relativeDestination == relativeSource || strings.HasPrefix(relativeDestination, relativeSource+"/") {
				return fmt.Errorf("不能移动到当前节点或其子节点下")
			}
			sourcePath, err := resolveLocalAbsolutePath(req.TargetDir, relativeSource)
			if err != nil {
				return err
			}
			destinationPath, err := resolveLocalAbsolutePath(req.TargetDir, relativeDestination)
			if err != nil {
				return err
			}
			destinationInfo, err := os.Stat(destinationPath)
			if err != nil {
				return err
			}
			if !destinationInfo.IsDir() {
				return fmt.Errorf("目标节点不是目录")
			}
			sourceBase := filepath.Base(sourcePath)
			nextPath := filepath.Join(destinationPath, sourceBase)
			if nextPath == sourcePath {
				return nil
			}
			if _, err := os.Stat(nextPath); err == nil {
				return fmt.Errorf("目标目录存在同名节点")
			}
			return os.Rename(sourcePath, nextPath)
		}, "目录结构已同步")
		return
	}
	treeMutationHandler(w, r, func(req DirectoryTreeMutationRequest) error {
		targetDir := strings.TrimSpace(req.TargetDir)
		if targetDir == "" {
			targetDir = getVPSSettings().WebRoot
		}
		position := -1
		if req.Position != nil {
			position = *req.Position
		}
		return treeStore.MoveNode(targetDir, req.Path, req.DestinationPath, position)
	}, "目录结构已同步")
}

func treeMutationHandler(w http.ResponseWriter, r *http.Request, apply func(req DirectoryTreeMutationRequest) error, successMessage string) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONPayload(w, http.StatusMethodNotAllowed, DirectoryTreeResponse{
			Success:    false,
			Error:      "Method not allowed",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	var req DirectoryTreeMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONPayload(w, http.StatusBadRequest, DirectoryTreeResponse{
			Success:    false,
			Error:      "请求参数格式错误",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}
	req.TargetDir = targetDir
	if err := apply(req); err != nil {
		writeJSONPayload(w, http.StatusBadRequest, DirectoryTreeResponse{
			Success:    false,
			Error:      err.Error(),
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	tree := treeStore.GetTree(targetDir)
	writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
		Success:    true,
		Message:    successMessage,
		Tree:       &tree,
		SyncStatus: "synced",
		TraceID:    traceID,
		Timestamp:  now,
	})
}

func remoteTreeMutationHandler(w http.ResponseWriter, r *http.Request, apply func(client *sftp.Client, req DirectoryTreeMutationRequest) error, successMessage string) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONPayload(w, http.StatusMethodNotAllowed, DirectoryTreeResponse{
			Success:    false,
			Error:      "Method not allowed",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	var req DirectoryTreeMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONPayload(w, http.StatusBadRequest, DirectoryTreeResponse{
			Success:    false,
			Error:      "请求参数格式错误",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}
	req.TargetDir = targetDir
	client, conn, err := newSFTPClient()
	if err != nil {
		writeJSONPayload(w, http.StatusInternalServerError, DirectoryTreeResponse{
			Success:    false,
			Error:      fmt.Sprintf("连接服务器失败: %v", err),
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	defer client.Close()
	defer conn.Close()
	if err := apply(client, req); err != nil {
		code := http.StatusBadRequest
		errText := strings.ToLower(err.Error())
		if errors.Is(err, os.ErrPermission) || strings.Contains(errText, "permission denied") {
			code = http.StatusForbidden
		} else if errors.Is(err, os.ErrNotExist) || strings.Contains(errText, "no such file") {
			code = http.StatusNotFound
		}
		writeJSONPayload(w, code, DirectoryTreeResponse{
			Success:    false,
			Error:      err.Error(),
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	tree, err := fetchRemoteDirectoryTree(targetDir)
	if err != nil {
		writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
			Success:    true,
			Message:    successMessage,
			SyncStatus: "pending",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
		Success:    true,
		Message:    successMessage,
		Tree:       &tree,
		SyncStatus: "synced",
		TraceID:    traceID,
		Timestamp:  now,
	})
}

func localTreeMutationHandler(w http.ResponseWriter, r *http.Request, apply func(req DirectoryTreeMutationRequest) error, successMessage string) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONPayload(w, http.StatusMethodNotAllowed, DirectoryTreeResponse{
			Success:    false,
			Error:      "Method not allowed",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	var req DirectoryTreeMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONPayload(w, http.StatusBadRequest, DirectoryTreeResponse{
			Success:    false,
			Error:      "请求参数格式错误",
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}
	req.TargetDir = targetDir
	if err := apply(req); err != nil {
		code := http.StatusBadRequest
		errText := strings.ToLower(err.Error())
		if errors.Is(err, os.ErrPermission) || strings.Contains(errText, "permission denied") {
			code = http.StatusForbidden
		} else if errors.Is(err, os.ErrNotExist) || strings.Contains(errText, "no such file") {
			code = http.StatusNotFound
		}
		writeJSONPayload(w, code, DirectoryTreeResponse{
			Success:    false,
			Error:      err.Error(),
			SyncStatus: "failed",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	tree, err := fetchLocalDirectoryTree(targetDir)
	if err != nil {
		writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
			Success:    true,
			Message:    successMessage,
			SyncStatus: "pending",
			TraceID:    traceID,
			Timestamp:  now,
		})
		return
	}
	writeJSONPayload(w, http.StatusOK, DirectoryTreeResponse{
		Success:    true,
		Message:    successMessage,
		Tree:       &tree,
		SyncStatus: "synced",
		TraceID:    traceID,
		Timestamp:  now,
	})
}

func loadDirectoryTree(targetDir string) (DirectoryTreeNode, error) {
	if appConfig.MockUpload {
		return treeStore.GetTree(targetDir), nil
	}
	if isLocalServerMode() {
		return fetchLocalDirectoryTree(targetDir)
	}
	return fetchRemoteDirectoryTree(targetDir)
}

func fetchRemoteDirectoryTree(targetDir string) (DirectoryTreeNode, error) {
	client, conn, err := newSFTPClient()
	if err != nil {
		return DirectoryTreeNode{}, err
	}
	defer client.Close()
	defer conn.Close()
	normalizedTarget := path.Clean(strings.ReplaceAll(strings.TrimSpace(targetDir), "\\", "/"))
	if normalizedTarget == "" {
		normalizedTarget = getVPSSettings().WebRoot
	}
	rootName := path.Base(normalizedTarget)
	if rootName == "." || rootName == "/" || rootName == "" {
		rootName = normalizedTarget
	}
	children, err := scanRemoteTree(client, normalizedTarget, "")
	if err != nil {
		return DirectoryTreeNode{}, err
	}
	return DirectoryTreeNode{
		Name:     rootName,
		Path:     "",
		Type:     "dir",
		Children: children,
	}, nil
}

func fetchLocalDirectoryTree(targetDir string) (DirectoryTreeNode, error) {
	normalizedTarget := filepath.Clean(strings.TrimSpace(targetDir))
	if normalizedTarget == "" || normalizedTarget == "." {
		normalizedTarget = getVPSSettings().WebRoot
	}
	rootName := filepath.Base(normalizedTarget)
	if rootName == "." || rootName == string(filepath.Separator) || rootName == "" {
		rootName = normalizedTarget
	}
	children, err := scanLocalTree(normalizedTarget, "")
	if err != nil {
		return DirectoryTreeNode{}, err
	}
	return DirectoryTreeNode{
		Name:     rootName,
		Path:     "",
		Type:     "dir",
		Children: children,
	}, nil
}

func newSFTPClient() (*sftp.Client, *ssh.Client, error) {
	current := getVPSSettings()
	config := &ssh.ClientConfig{
		User: current.User,
		Auth: []ssh.AuthMethod{
			ssh.Password(current.Pass),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         appConfig.DialTimeout,
	}
	conn, err := ssh.Dial("tcp", fmt.Sprintf("%s:%s", current.Host, current.Port), config)
	if err != nil {
		return nil, nil, err
	}
	client, err := sftp.NewClient(conn)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return client, conn, nil
}

func normalizeRelativeTreeForMutation(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	value = strings.ReplaceAll(value, "\\", "/")
	parts := strings.Split(value, "/")
	safeParts := make([]string, 0, len(parts))
	for _, segment := range parts {
		segment = strings.TrimSpace(segment)
		if segment == "" || segment == "." {
			continue
		}
		if segment == ".." {
			return "", fmt.Errorf("路径非法")
		}
		safeParts = append(safeParts, segment)
	}
	return strings.Join(safeParts, "/"), nil
}

func resolveRemoteAbsolutePath(targetDir, relativePath string) (string, error) {
	root := path.Clean(strings.ReplaceAll(strings.TrimSpace(targetDir), "\\", "/"))
	if root == "" {
		return "", fmt.Errorf("目标目录不能为空")
	}
	relative, err := normalizeRelativeTreeForMutation(relativePath)
	if err != nil {
		return "", err
	}
	joined := root
	if relative != "" {
		joined = path.Clean(path.Join(root, relative))
	}
	if root != "/" {
		if joined != root && !strings.HasPrefix(joined, root+"/") {
			return "", fmt.Errorf("路径越界")
		}
	}
	return joined, nil
}

func resolveLocalAbsolutePath(targetDir, relativePath string) (string, error) {
	root := filepath.Clean(strings.TrimSpace(targetDir))
	if root == "" || root == "." {
		return "", fmt.Errorf("目标目录不能为空")
	}
	relative, err := normalizeRelativeTreeForMutation(relativePath)
	if err != nil {
		return "", err
	}
	joined := root
	if relative != "" {
		joined = filepath.Clean(filepath.Join(root, filepath.FromSlash(relative)))
	}
	if root != string(filepath.Separator) {
		prefix := root + string(filepath.Separator)
		if joined != root && !strings.HasPrefix(joined, prefix) {
			return "", fmt.Errorf("路径越界")
		}
	}
	return joined, nil
}

func removeRemotePathRecursive(client *sftp.Client, targetPath string) error {
	info, err := client.Stat(targetPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return client.Remove(targetPath)
	}
	entries, err := client.ReadDir(targetPath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		child := path.Join(targetPath, name)
		if err := removeRemotePathRecursive(client, child); err != nil {
			return err
		}
	}
	return client.RemoveDirectory(targetPath)
}

func scanLocalTree(localDir, currentPath string) ([]DirectoryTreeNode, error) {
	entries, err := os.ReadDir(localDir)
	if err != nil {
		return nil, err
	}
	children := make([]DirectoryTreeNode, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		nextPath := name
		if currentPath != "" {
			nextPath = currentPath + "/" + name
		}
		if entry.IsDir() {
			nested, nestedErr := scanLocalTree(filepath.Join(localDir, name), nextPath)
			if nestedErr != nil {
				return nil, nestedErr
			}
			children = append(children, DirectoryTreeNode{
				Name:     name,
				Path:     nextPath,
				Type:     "dir",
				Children: nested,
			})
			continue
		}
		children = append(children, DirectoryTreeNode{
			Name: name,
			Path: nextPath,
			Type: "file",
		})
	}
	sort.Slice(children, func(i, j int) bool {
		left := children[i]
		right := children[j]
		if left.Type != right.Type {
			return left.Type == "dir"
		}
		return strings.ToLower(left.Name) < strings.ToLower(right.Name)
	})
	return children, nil
}

func scanRemoteTree(client *sftp.Client, remoteDir, currentPath string) ([]DirectoryTreeNode, error) {
	entries, err := client.ReadDir(remoteDir)
	if err != nil {
		return nil, err
	}
	children := make([]DirectoryTreeNode, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		nextPath := name
		if currentPath != "" {
			nextPath = currentPath + "/" + name
		}
		if entry.IsDir() {
			nested, nestedErr := scanRemoteTree(client, path.Join(remoteDir, name), nextPath)
			if nestedErr != nil {
				return nil, nestedErr
			}
			children = append(children, DirectoryTreeNode{
				Name:     name,
				Path:     nextPath,
				Type:     "dir",
				Children: nested,
			})
			continue
		}
		children = append(children, DirectoryTreeNode{
			Name: name,
			Path: nextPath,
			Type: "file",
		})
	}
	sort.Slice(children, func(i, j int) bool {
		left := children[i]
		right := children[j]
		if left.Type != right.Type {
			return left.Type == "dir"
		}
		return strings.ToLower(left.Name) < strings.ToLower(right.Name)
	})
	return children, nil
}

func fileBrowserHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w)
	traceID := getTraceID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSONPayload(w, http.StatusMethodNotAllowed, FileBrowserResponse{
			Success:   false,
			Error:     "Method not allowed",
			TraceID:   traceID,
			Timestamp: now,
		})
		return
	}
	targetDir := strings.TrimSpace(r.URL.Query().Get("targetDir"))
	if targetDir == "" {
		targetDir = getVPSSettings().WebRoot
	}
	sortBy := normalizeSortField(r.URL.Query().Get("sortBy"))
	order := normalizeSortOrder(r.URL.Query().Get("order"))
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	waitSec := parseWaitSeconds(r.URL.Query().Get("waitSec"))
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	for {
		items, snapshot, err := scanDirectoryEntries(targetDir, sortBy, order)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				writeJSONPayload(w, http.StatusForbidden, FileBrowserResponse{
					Success:   false,
					Error:     "目录访问被拒绝，请检查权限",
					RootDir:   targetDir,
					SortBy:    sortBy,
					Order:     order,
					TraceID:   traceID,
					Timestamp: now,
				})
				return
			}
			if errors.Is(err, os.ErrNotExist) {
				writeJSONPayload(w, http.StatusNotFound, FileBrowserResponse{
					Success:   false,
					Error:     "目录不存在",
					RootDir:   targetDir,
					SortBy:    sortBy,
					Order:     order,
					TraceID:   traceID,
					Timestamp: now,
				})
				return
			}
			writeJSONPayload(w, http.StatusInternalServerError, FileBrowserResponse{
				Success:   false,
				Error:     fmt.Sprintf("扫描目录失败: %v", err),
				RootDir:   targetDir,
				SortBy:    sortBy,
				Order:     order,
				TraceID:   traceID,
				Timestamp: now,
			})
			return
		}
		if since == "" || snapshot != since || time.Now().After(deadline) || waitSec == 0 {
			resp := FileBrowserResponse{
				Success:   true,
				RootDir:   targetDir,
				SortBy:    sortBy,
				Order:     order,
				Snapshot:  snapshot,
				Items:     items,
				TraceID:   traceID,
				Timestamp: now,
			}
			if len(items) == 0 {
				resp.Message = "目录为空"
			}
			writeJSONPayload(w, http.StatusOK, resp)
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func buildPublicURL(publicBaseURL, webRoot, targetDir, relativePath string) string {
	base := strings.TrimRight(publicBaseURL, "/")
	relPath := strings.TrimPrefix(targetDir, webRoot)
	relPath = strings.Trim(relPath, "/")
	parts := []string{}
	if relPath != "" {
		parts = append(parts, strings.Split(relPath, "/")...)
	}
	relativePath = strings.Trim(normalizeRelativePath(relativePath, ""), "/")
	if relativePath != "" {
		parts = append(parts, strings.Split(relativePath, "/")...)
	}
	for i := range parts {
		parts[i] = escapeSegment(parts[i])
	}
	if len(parts) == 0 {
		return base
	}
	return fmt.Sprintf("%s/%s", base, strings.Join(parts, "/"))
}

func parseWaitSeconds(raw string) int {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	if parsed < 0 {
		return 0
	}
	if parsed > 20 {
		return 20
	}
	return parsed
}

func normalizeSortField(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "size":
		return "size"
	case "modified", "modifiedat", "mtime":
		return "modified"
	default:
		return "name"
	}
}

func normalizeSortOrder(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "desc") {
		return "desc"
	}
	return "asc"
}

func scanDirectoryEntries(rootDir, sortBy, order string) ([]FileBrowserItem, string, error) {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		if appConfig.MockUpload || isLocalServerMode() {
			return nil, "", err
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
		client, conn, connErr := newSFTPClient()
		if connErr != nil {
			return nil, "", connErr
		}
		defer client.Close()
		defer conn.Close()
		remoteEntries, remoteErr := client.ReadDir(rootDir)
		if remoteErr != nil {
			return nil, "", remoteErr
		}
		items := make([]FileBrowserItem, 0, len(remoteEntries))
		for _, info := range remoteEntries {
			name := info.Name()
			isDir := info.IsDir()
			modified := info.ModTime().UTC()
			itemType := resolveFileTypeByName(isDir, name)
			items = append(items, FileBrowserItem{
				Name:       name,
				Type:       itemType,
				Size:       info.Size(),
				ModifiedAt: modified.Format(time.RFC3339),
				Path:       path.Join(rootDir, name),
				Icon:       resolveFileIconByName(isDir, name),
			})
		}
		return sortAndSnapshotFileItems(items, sortBy, order), snapshotFileItems(items), nil
	}
	items := make([]FileBrowserItem, 0, len(entries))
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		name := entry.Name()
		modified := info.ModTime().UTC()
		itemType := resolveFileTypeByName(entry.IsDir(), name)
		items = append(items, FileBrowserItem{
			Name:       name,
			Type:       itemType,
			Size:       info.Size(),
			ModifiedAt: modified.Format(time.RFC3339),
			Path:       filepath.Join(rootDir, name),
			Icon:       resolveFileIconByName(entry.IsDir(), name),
		})
	}
	return sortAndSnapshotFileItems(items, sortBy, order), snapshotFileItems(items), nil
}

func sortAndSnapshotFileItems(items []FileBrowserItem, sortBy, order string) []FileBrowserItem {
	sort.Slice(items, func(i, j int) bool {
		left := items[i]
		right := items[j]
		cmp := 0
		switch sortBy {
		case "size":
			if left.Size == right.Size {
				cmp = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
			} else {
				if left.Size < right.Size {
					cmp = -1
				} else {
					cmp = 1
				}
			}
		case "modified":
			if left.ModifiedAt == right.ModifiedAt {
				cmp = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
			} else {
				if left.ModifiedAt < right.ModifiedAt {
					cmp = -1
				} else {
					cmp = 1
				}
			}
		default:
			cmp = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
		}
		if order == "desc" {
			return cmp > 0
		}
		return cmp < 0
	})
	return items
}

func snapshotFileItems(items []FileBrowserItem) string {
	hash := sha256.New()
	for _, item := range items {
		_, _ = hash.Write([]byte(item.Name))
		_, _ = hash.Write([]byte("|"))
		_, _ = hash.Write([]byte(item.Type))
		_, _ = hash.Write([]byte("|"))
		_, _ = hash.Write([]byte(strconv.FormatInt(item.Size, 10)))
		_, _ = hash.Write([]byte("|"))
		_, _ = hash.Write([]byte(item.ModifiedAt))
		_, _ = hash.Write([]byte("|"))
		_, _ = hash.Write([]byte(item.Path))
		_, _ = hash.Write([]byte("\n"))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func resolveFileType(entry os.DirEntry, name string) string {
	return resolveFileTypeByName(entry.IsDir(), name)
}

func resolveFileIcon(entry os.DirEntry, name string) string {
	return resolveFileIconByName(entry.IsDir(), name)
}

func resolveFileTypeByName(isDir bool, name string) string {
	if isDir {
		return "folder"
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if ext == "" {
		return "file"
	}
	return ext
}

func resolveFileIconByName(isDir bool, name string) string {
	if isDir {
		return "folder"
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	switch ext {
	case "jpg", "jpeg", "png", "gif", "webp", "svg":
		return "image"
	case "mp4", "mov", "avi":
		return "video"
	case "mp3", "wav", "flac":
		return "audio"
	case "zip", "tar", "gz", "rar":
		return "archive"
	case "html", "htm":
		return "globe"
	case "css":
		return "palette"
	case "js", "ts":
		return "code"
	case "json", "yaml", "yml", "toml":
		return "text"
	case "go", "py", "java", "rs", "c", "cpp":
		return "code"
	case "md", "txt":
		return "text"
	case "pdf":
		return "pdf"
	default:
		return "package"
	}
}

func escapeSegment(v string) string {
	return strings.ReplaceAll(url.PathEscape(v), "+", "%20")
}

func loadConfig() AppConfig {
	maxUploadMB := int64(256)
	if v := os.Getenv("UPLOAD_MAX_MB"); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil && parsed > 0 {
			maxUploadMB = parsed
		}
	}
	timeoutSec := int64(5)
	if v := os.Getenv("SSH_DIAL_TIMEOUT_SEC"); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil && parsed > 0 {
			timeoutSec = parsed
		}
	}
	host := getEnv("UPLOAD_TARGET_HOST", "192.168.3.99")
	return AppConfig{
		Version:       AppVersion,
		Host:          host,
		Port:          getEnv("UPLOAD_TARGET_PORT", "22"),
		User:          getEnv("UPLOAD_TARGET_USER", "root"),
		Pass:          getEnv("UPLOAD_TARGET_PASS", "1qaz2wsx@leigod"),
		ListenAddr:    getEnv("UPLOAD_LISTEN_ADDR", ":8080"),
		WebRoot:       strings.TrimRight(getEnv("UPLOAD_WEB_ROOT", "/var/www"), "/"),
		PublicBaseURL: getEnv("UPLOAD_PUBLIC_BASE_URL", fmt.Sprintf("http://%s", host)),
		MaxUploadMB:   maxUploadMB,
		MockUpload:    strings.EqualFold(getEnv("UPLOAD_MOCK", "false"), "true"),
		DialTimeout:   time.Duration(timeoutSec) * time.Second,
	}
}

func getVPSSettings() VPSSettings {
	settingsMu.RLock()
	defer settingsMu.RUnlock()
	return vpsSettings
}

func setVPSSettings(next VPSSettings) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	vpsSettings = next
}

func normalizeServerMode(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "local") {
		return "local"
	}
	return "vps"
}

func isLocalServerMode() bool {
	return normalizeServerMode(getVPSSettings().ServerMode) == "local"
}

func normalizeVPSSettings(raw VPSSettings, fallback AppConfig) VPSSettings {
	settings := VPSSettings{
		ServerMode:    normalizeServerMode(raw.ServerMode),
		Host:          strings.TrimSpace(raw.Host),
		Port:          strings.TrimSpace(raw.Port),
		User:          strings.TrimSpace(raw.User),
		Pass:          raw.Pass,
		WebRoot:       strings.TrimSpace(raw.WebRoot),
		PublicBaseURL: strings.TrimSpace(raw.PublicBaseURL),
	}
	if settings.Host == "" {
		settings.Host = fallback.Host
	}
	if settings.Port == "" {
		settings.Port = fallback.Port
	}
	if settings.User == "" {
		settings.User = fallback.User
	}
	if settings.Pass == "" {
		settings.Pass = fallback.Pass
	}
	settings.WebRoot = strings.TrimRight(strings.ReplaceAll(settings.WebRoot, "\\", "/"), "/")
	if settings.WebRoot == "" {
		settings.WebRoot = strings.TrimRight(strings.ReplaceAll(fallback.WebRoot, "\\", "/"), "/")
	}
	if !strings.HasPrefix(settings.WebRoot, "/") {
		settings.WebRoot = "/" + settings.WebRoot
	}
	if settings.PublicBaseURL == "" {
		settings.PublicBaseURL = fmt.Sprintf("http://%s", settings.Host)
	}
	return settings
}

func loadVPSSettings(fallback AppConfig) VPSSettings {
	defaults := normalizeVPSSettings(VPSSettings{
		ServerMode:    "vps",
		Host:          fallback.Host,
		Port:          fallback.Port,
		User:          fallback.User,
		Pass:          fallback.Pass,
		WebRoot:       fallback.WebRoot,
		PublicBaseURL: fallback.PublicBaseURL,
	}, fallback)
	raw, err := os.ReadFile("vps_settings.json")
	if err != nil {
		return defaults
	}
	var persisted VPSSettings
	if err := json.Unmarshal(raw, &persisted); err != nil {
		return defaults
	}
	return normalizeVPSSettings(persisted, fallback)
}

func saveVPSSettings(settings VPSSettings) error {
	payload, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile("vps_settings.json", payload, 0600)
}

func getEnv(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}

func getTraceID(r *http.Request) string {
	traceID := strings.TrimSpace(r.Header.Get("X-Trace-Id"))
	if traceID != "" {
		return traceID
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("trace-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func normalizeRelativePath(relativePath, fallbackFileName string) string {
	p := strings.TrimSpace(relativePath)
	if p == "" {
		p = fallbackFileName
	}
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "/")
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	for strings.HasPrefix(p, "../") {
		p = strings.TrimPrefix(p, "../")
	}
	if p == "." || p == "" {
		if fallbackFileName == "" {
			return ""
		}
		return filepath.Base(fallbackFileName)
	}
	return p
}

func pickPrimaryRelativePath(relativePaths []string) string {
	if len(relativePaths) == 0 {
		return ""
	}
	best := normalizeRelativePath(relativePaths[0], "")
	bestDepth := strings.Count(best, "/")
	bestIsIndex := strings.EqualFold(path.Base(best), "index.html")
	for _, item := range relativePaths {
		normalized := normalizeRelativePath(item, "")
		isIndex := strings.EqualFold(path.Base(normalized), "index.html")
		depth := strings.Count(normalized, "/")
		if isIndex && !bestIsIndex {
			best = normalized
			bestDepth = depth
			bestIsIndex = true
			continue
		}
		if isIndex == bestIsIndex && depth < bestDepth {
			best = normalized
			bestDepth = depth
		}
	}
	return best
}

func newDirectoryTreeStore() *directoryTreeStore {
	return &directoryTreeStore{
		roots: make(map[string]*directoryTreeInternalNode),
	}
}

func newDirectoryTreeInternalNode(name, nodeType string) *directoryTreeInternalNode {
	return &directoryTreeInternalNode{
		name:     name,
		nodeType: nodeType,
		children: make(map[string]*directoryTreeInternalNode),
		order:    make([]string, 0),
	}
}

func (s *directoryTreeStore) AddFile(targetDir, relativePath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.ensureRootLocked(targetDir)
	normalized := normalizeTreePath(relativePath)
	if normalized == "" {
		return
	}
	segments := strings.Split(normalized, "/")
	current := root
	for i, segment := range segments {
		if segment == "" {
			continue
		}
		child, exists := current.children[segment]
		if !exists {
			nodeType := "dir"
			if i == len(segments)-1 {
				nodeType = "file"
			}
			child = newDirectoryTreeInternalNode(segment, nodeType)
			current.children[segment] = child
			current.order = append(current.order, segment)
		} else if i == len(segments)-1 {
			child.nodeType = "file"
		}
		ensureOrderContains(current, segment)
		current = child
	}
}

func (s *directoryTreeStore) CreateFolder(targetDir, parentPath, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	folderName, err := normalizeNodeName(name)
	if err != nil {
		return err
	}
	root := s.ensureRootLocked(targetDir)
	_, parent, _, err := s.findNodeByPathLocked(root, parentPath)
	if err != nil {
		return err
	}
	if parent.nodeType != "dir" {
		return fmt.Errorf("父节点不是目录")
	}
	if _, exists := parent.children[folderName]; exists {
		return fmt.Errorf("同名节点已存在")
	}
	parent.children[folderName] = newDirectoryTreeInternalNode(folderName, "dir")
	parent.order = append(parent.order, folderName)
	return nil
}

func (s *directoryTreeStore) RenameNode(targetDir, nodePath, newName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	targetName, err := normalizeNodeName(newName)
	if err != nil {
		return err
	}
	root := s.ensureRootLocked(targetDir)
	parent, node, oldKey, err := s.findNodeByPathLocked(root, nodePath)
	if err != nil {
		return err
	}
	if node == root {
		return fmt.Errorf("根节点不支持重命名")
	}
	if oldKey == targetName {
		return nil
	}
	if _, exists := parent.children[targetName]; exists {
		return fmt.Errorf("同名节点已存在")
	}
	delete(parent.children, oldKey)
	node.name = targetName
	parent.children[targetName] = node
	for i, key := range parent.order {
		if key == oldKey {
			parent.order[i] = targetName
			return nil
		}
	}
	parent.order = append(parent.order, targetName)
	return nil
}

func (s *directoryTreeStore) DeleteNode(targetDir, nodePath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.ensureRootLocked(targetDir)
	parent, node, key, err := s.findNodeByPathLocked(root, nodePath)
	if err != nil {
		return err
	}
	if node == root {
		return fmt.Errorf("根节点不支持删除")
	}
	delete(parent.children, key)
	parent.order = removeOrderKey(parent.order, key)
	return nil
}

func (s *directoryTreeStore) MoveNode(targetDir, sourcePath, destinationPath string, position int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.ensureRootLocked(targetDir)
	sourceParent, sourceNode, sourceKey, err := s.findNodeByPathLocked(root, sourcePath)
	if err != nil {
		return err
	}
	if sourceNode == root {
		return fmt.Errorf("根节点不支持移动")
	}
	destinationNormalized := normalizeTreePath(destinationPath)
	_, destinationNode, _, err := s.findNodeByPathLocked(root, destinationNormalized)
	if err != nil {
		return err
	}
	if destinationNode.nodeType != "dir" {
		return fmt.Errorf("目标节点不是目录")
	}
	sourceNormalized := normalizeTreePath(sourcePath)
	if sourceNode.nodeType == "dir" && destinationNormalized != "" {
		if destinationNormalized == sourceNormalized || strings.HasPrefix(destinationNormalized, sourceNormalized+"/") {
			return fmt.Errorf("不能移动到当前节点或其子节点下")
		}
	}
	if sourceParent != destinationNode {
		if _, exists := destinationNode.children[sourceKey]; exists {
			return fmt.Errorf("目标目录存在同名节点")
		}
	}
	sourceIndex := findOrderIndex(sourceParent.order, sourceKey)
	if sourceIndex < 0 {
		return fmt.Errorf("节点顺序状态异常")
	}
	delete(sourceParent.children, sourceKey)
	sourceParent.order = removeOrderKey(sourceParent.order, sourceKey)
	if position < 0 || position > len(destinationNode.order) {
		position = len(destinationNode.order)
	}
	if sourceParent == destinationNode && sourceIndex < position {
		position--
	}
	if position < 0 {
		position = 0
	}
	destinationNode.children[sourceKey] = sourceNode
	destinationNode.order = insertOrderKey(destinationNode.order, sourceKey, position)
	return nil
}

func (s *directoryTreeStore) GetTree(targetDir string) DirectoryTreeNode {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.ensureRootLocked(targetDir)
	return convertTreeNode(root, "")
}

func (s *directoryTreeStore) ensureRootLocked(targetDir string) *directoryTreeInternalNode {
	key := strings.TrimSpace(targetDir)
	if key == "" {
		key = getVPSSettings().WebRoot
	}
	root, exists := s.roots[key]
	if exists {
		return root
	}
	cleaned := path.Clean(strings.ReplaceAll(key, "\\", "/"))
	rootName := path.Base(cleaned)
	if rootName == "." || rootName == "/" || rootName == "" {
		rootName = key
	}
	root = newDirectoryTreeInternalNode(rootName, "dir")
	s.roots[key] = root
	return root
}

func (s *directoryTreeStore) findNodeByPathLocked(root *directoryTreeInternalNode, nodePath string) (*directoryTreeInternalNode, *directoryTreeInternalNode, string, error) {
	normalized := normalizeTreePath(nodePath)
	if normalized == "" {
		return root, root, "", nil
	}
	segments := strings.Split(normalized, "/")
	current := root
	var parent *directoryTreeInternalNode
	lastKey := ""
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		next, exists := current.children[segment]
		if !exists {
			return nil, nil, "", fmt.Errorf("节点不存在: %s", normalized)
		}
		parent = current
		current = next
		lastKey = segment
	}
	if parent == nil {
		return root, root, "", nil
	}
	return parent, current, lastKey, nil
}

func normalizeNodeName(name string) (string, error) {
	value := strings.TrimSpace(name)
	if value == "" {
		return "", fmt.Errorf("名称不能为空")
	}
	if value == "." || value == ".." {
		return "", fmt.Errorf("名称非法")
	}
	if strings.Contains(value, "/") || strings.Contains(value, "\\") {
		return "", fmt.Errorf("名称不能包含路径分隔符")
	}
	return value, nil
}

func normalizeTreePath(nodePath string) string {
	normalized := normalizeRelativePath(nodePath, "")
	if normalized == "." {
		return ""
	}
	return strings.Trim(normalized, "/")
}

func ensureOrderContains(node *directoryTreeInternalNode, key string) {
	if findOrderIndex(node.order, key) >= 0 {
		return
	}
	node.order = append(node.order, key)
}

func findOrderIndex(order []string, key string) int {
	for i, item := range order {
		if item == key {
			return i
		}
	}
	return -1
}

func removeOrderKey(order []string, key string) []string {
	result := make([]string, 0, len(order))
	for _, item := range order {
		if item != key {
			result = append(result, item)
		}
	}
	return result
}

func insertOrderKey(order []string, key string, position int) []string {
	if position < 0 {
		position = 0
	}
	if position > len(order) {
		position = len(order)
	}
	result := make([]string, 0, len(order)+1)
	result = append(result, order[:position]...)
	result = append(result, key)
	result = append(result, order[position:]...)
	return result
}

func convertTreeNode(node *directoryTreeInternalNode, currentPath string) DirectoryTreeNode {
	result := DirectoryTreeNode{
		Name: node.name,
		Path: currentPath,
		Type: node.nodeType,
	}
	if len(node.children) == 0 {
		return result
	}
	keys := make([]string, 0, len(node.order)+len(node.children))
	seen := make(map[string]struct{}, len(node.children))
	for _, key := range node.order {
		if _, exists := node.children[key]; !exists {
			continue
		}
		keys = append(keys, key)
		seen[key] = struct{}{}
	}
	for key := range node.children {
		if _, exists := seen[key]; exists {
			continue
		}
		keys = append(keys, key)
	}
	children := make([]DirectoryTreeNode, 0, len(keys))
	for _, key := range keys {
		child := node.children[key]
		nextPath := key
		if currentPath != "" {
			nextPath = currentPath + "/" + key
		}
		children = append(children, convertTreeNode(child, nextPath))
	}
	result.Children = children
	return result
}

func writeJSON(w http.ResponseWriter, status int, payload UploadResponse) {
	writeJSONPayload(w, status, payload)
}

func writeJSONPayload(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func setCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Trace-Id, X-User-Id")
}

func logEvent(event string, fields map[string]any) {
	payload := map[string]any{
		"event": event,
	}
	for k, v := range fields {
		payload[k] = v
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		log.Printf("{\"event\":\"log_encode_failed\",\"error\":%q}", err.Error())
		return
	}
	log.Println(string(raw))
}
