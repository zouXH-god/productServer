package server

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func (a *App) rerunWorkflow(c *gin.Context) {
	pid, ok := parseID(c, "id")
	if !ok {
		return
	}
	project, _, ok := a.projectAccess(c, pid, projectDevelop)
	if !ok {
		return
	}
	rid, ok := parseID(c, "runId")
	if !ok {
		return
	}
	var original WorkflowRun
	if a.db.Where("id = ? AND project_id = ?", rid, pid).First(&original).Error != nil {
		fail(c, 404, "not_found", "run not found")
		return
	}
	switch original.Status {
	case "succeeded", "failed", "cancelled":
	default:
		fail(c, 409, "run_not_finished", "only finished runs can be rerun")
		return
	}
	var workflow Workflow
	if a.db.Where("id = ? AND project_id = ?", original.WorkflowID, pid).First(&workflow).Error != nil {
		fail(c, 404, "not_found", "workflow no longer exists")
		return
	}
	var definition WorkflowDefinition
	if json.Unmarshal([]byte(original.Snapshot), &definition) != nil || !validateDefinition(definition) {
		fail(c, 409, "invalid_snapshot", "original workflow snapshot is unavailable or invalid")
		return
	}
	// Preserve the original graph even if the workflow has since been edited.
	workflow.Definition = original.Snapshot
	var release Release
	if project.Type != "scheduled" {
		if original.ReleaseID == 0 || a.db.Where("id = ? AND project_id = ?", original.ReleaseID, pid).First(&release).Error != nil {
			fail(c, 404, "not_found", "original release no longer exists")
			return
		}
	}
	var run WorkflowRun
	err := a.db.Transaction(func(tx *gorm.DB) error {
		var err error
		if project.Type == "scheduled" {
			run, err = createEmptyRun(tx, a.cfg, workflow, project, "manual", nil, false)
		} else {
			run, err = createArtifactRun(tx, a.cfg, workflow, release, "manual")
		}
		return err
	})
	if err != nil {
		fail(c, 500, "run_failed", "unable to create a new workflow run")
		return
	}
	c.JSON(201, run)
}
