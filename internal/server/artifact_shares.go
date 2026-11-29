package server

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type artifactShareResponse struct {
	ArtifactShare
	URL string `json:"url"`
}

func shareResponse(share ArtifactShare) artifactShareResponse {
	return artifactShareResponse{ArtifactShare: share, URL: "/api/shares/" + share.ID}
}

func (a *App) artifactShareProject(c *gin.Context) (uint, bool) {
	id, ok := parseID(c, "id")
	if !ok {
		return 0, false
	}
	project, _, ok := a.projectAccess(c, id, projectAdmin)
	if !ok {
		return 0, false
	}
	if project.Type != "artifact" {
		fail(c, 400, "invalid_project_type", "only artifact projects support file shares")
		return 0, false
	}
	return id, true
}

func (a *App) listArtifactShares(c *gin.Context) {
	id, ok := a.artifactShareProject(c)
	if !ok {
		return
	}
	var shares []ArtifactShare
	if err := a.db.Where("project_id = ?", id).Order("created_at DESC, id DESC").Find(&shares).Error; err != nil {
		fail(c, 500, "database_error", "unable to list file shares")
		return
	}
	items := make([]artifactShareResponse, 0, len(shares))
	for _, share := range shares {
		items = append(items, shareResponse(share))
	}
	c.JSON(200, items)
}

func (a *App) createArtifactShare(c *gin.Context) {
	id, ok := a.artifactShareProject(c)
	if !ok {
		return
	}
	var in struct {
		File    string `json:"file"`
		Version string `json:"version"`
	}
	if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.File) == "" || len(in.File) > 1024 || len(in.Version) > 255 {
		fail(c, 400, "invalid_request", "file is required (up to 1024 bytes); version must be at most 255 bytes")
		return
	}
	in.Version = strings.TrimSpace(in.Version)
	if in.Version == "latest" {
		in.Version = ""
	}
	if _, _, ok = a.resolveSharedArtifact(c, id, in.Version, in.File); !ok {
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		fail(c, 500, "internal_error", "unable to generate file share")
		return
	}
	share := ArtifactShare{ID: base64.RawURLEncoding.EncodeToString(b), ProjectID: id, File: in.File, Version: in.Version}
	if err := a.db.Create(&share).Error; err != nil {
		fail(c, 500, "database_error", "unable to create file share")
		return
	}
	c.JSON(201, shareResponse(share))
}

func (a *App) deleteArtifactShare(c *gin.Context) {
	id, ok := a.artifactShareProject(c)
	if !ok {
		return
	}
	result := a.db.Where("id = ? AND project_id = ?", c.Param("shareId"), id).Delete(&ArtifactShare{})
	if result.Error != nil {
		fail(c, 500, "database_error", "unable to delete file share")
		return
	}
	if result.RowsAffected == 0 {
		fail(c, 404, "not_found", "file share not found")
		return
	}
	c.Status(204)
}

func (a *App) sharedArtifactDownload(c *gin.Context) {
	var share ArtifactShare
	if err := a.db.First(&share, "id = ?", c.Param("shareId")).Error; err != nil {
		shareLookupError(c, err, "file share not found")
		return
	}
	version := share.Version
	if requested, exists := c.GetQuery("version"); exists {
		version = strings.TrimSpace(requested)
	}
	release, file, ok := a.resolveSharedArtifact(c, share.ProjectID, version, share.File)
	if !ok {
		return
	}
	// The file name is always read from the share, never from query parameters.
	a.serveArtifact(c, share.ProjectID, release.ID, file, "file_share", nil)
}

func shareLookupError(c *gin.Context, err error, message string) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "not_found", message)
	} else {
		fail(c, 500, "database_error", "unable to resolve shared artifact")
	}
}

func (a *App) resolveSharedArtifact(c *gin.Context, projectID uint, version, filename string) (Release, ArtifactFile, bool) {
	var release Release
	var file ArtifactFile
	query := a.db.Where("project_id = ?", projectID)
	if version == "" || version == "latest" {
		query = query.Order("created_at DESC").Order("id DESC")
	} else {
		query = query.Where("version = ?", version)
	}
	if err := query.First(&release).Error; err != nil {
		shareLookupError(c, err, "release not found")
		return release, file, false
	}
	if err := a.db.Where("release_id = ? AND original_name = ?", release.ID, filename).First(&file).Error; err != nil {
		shareLookupError(c, err, "file not found in the selected release")
		return release, file, false
	}
	path := filepath.Join(a.cfg.StorageDir, strconv.FormatUint(uint64(projectID), 10), strconv.FormatUint(uint64(release.ID), 10), file.StoredName)
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		fail(c, 404, "not_found", "artifact file not found on storage")
		return release, file, false
	}
	return release, file, true
}
