package gin

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gmc-norr/cleve"
	"github.com/gmc-norr/cleve/mongo"
	"github.com/google/uuid"
)

// Interface for reading analyses from the database.
type AnalysisGetter interface {
	Analyses(cleve.AnalysisFilter) (cleve.AnalysisResult, error)
	AnalysesFiles(cleve.AnalysisFileFilter) ([]cleve.AnalysisFile, error)
	Analysis(analysisId uuid.UUID, runId ...string) (*cleve.Analysis, error)
}

// Interface for storing/updating analyses in the database.
type AnalysisSetter interface {
	CreateAnalysis(*cleve.Analysis) error
	SetAnalysisState(analysisId uuid.UUID, state cleve.State) error
	SetAnalysisPath(analysisId uuid.UUID, path string) error
	SetAnalysisFiles(analysisId uuid.UUID, files []cleve.AnalysisFile) error
}

// Interface for both getting and storing/updating analyses.
type AnalysisGetterSetter interface {
	AnalysisGetter
	AnalysisSetter
}

func AnalysesHandler(db AnalysisGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		runId := c.Param("runId")
		filter, err := getAnalysisFilter(c)
		if runId != "" {
			filter.RunId = runId
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		analyses, err := db.Analyses(filter)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				c.JSON(http.StatusOK, analyses)
				return
			}
			if mongo.IsRegexError(err) {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, analyses)
	}
}

func AnalysesFileHandler(db AnalysisGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		filter, err := getAnalysisFileFilter(c)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		files, err := db.AnalysesFiles(filter)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, files)
	}
}

func AnalysisHandler(db AnalysisGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		analysisId, err := uuid.Parse(c.Param("analysisId"))
		if err != nil {
			c.AbortWithStatusJSON(
				http.StatusNotFound,
				gin.H{"error": "invalid analysis ID", "details": err},
			)
			return
		}
		runId := c.Param("runId")
		analysis, err := db.Analysis(analysisId, runId)
		if err != nil {
			if err == mongo.ErrNoDocuments {
				payload := gin.H{
					"error":       "analysis not found",
					"analysis_id": analysisId,
				}
				if runId != "" {
					payload["run_id"] = runId
				}
				c.AbortWithStatusJSON(
					http.StatusNotFound,
					payload,
				)
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, analysis)
	}
}

func AnalysisFileHandler(db AnalysisGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		filter, err := getAnalysisFileFilter(c)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		files, err := db.AnalysesFiles(filter)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, files)
	}
}

func AnalysisFilePrefixHandler(db AnalysisGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		filter, err := getAnalysisFileFilter(c)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		files, err := db.AnalysesFiles(filter)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": err.Error()})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"file_count": len(files),
			"prefix":     cleve.AnalysisFiles(files).CommonPrefix(),
		})
	}
}

func AddAnalysisHandler(db AnalysisGetterSetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		var params struct {
			Path            string                     `json:"path" binding:"required"`
			RunId           string                     `json:"run_id" binding:"required"`
			State           cleve.State                `json:"state" binding:"required"`
			Software        string                     `json:"software" binding:"required"`
			SoftwareVersion string                     `json:"software_version" binding:"required"`
			InputFiles      []cleve.AnalysisFileFilter `json:"input_files"`
			OutputFiles     []cleve.AnalysisFile       `json:"output_files"`
		}

		if err := c.ShouldBind(&params); err != nil {
			c.AbortWithStatusJSON(
				http.StatusBadRequest,
				gin.H{"error": err.Error(), "when": "parsing request body"},
			)
			return
		}

		a := cleve.Analysis{
			AnalysisId:      uuid.New(),
			Runs:            []string{params.RunId},
			Path:            params.Path,
			Software:        params.Software,
			SoftwareVersion: params.SoftwareVersion,
			InputFiles:      params.InputFiles,
			OutputFiles:     params.OutputFiles,
		}
		a.StateHistory.Add(params.State)

		// Check that the analysis doesn't already exist.
		// Base this on the path and software.
		filter := cleve.NewAnalysisFilter()
		filter.Path = a.Path
		filter.Software = a.Software
		res, err := db.Analyses(filter)
		if err != nil {
			c.AbortWithStatusJSON(
				http.StatusInternalServerError,
				gin.H{
					"error": err.Error(),
					"when":  "checking if analysis already exists",
				},
			)
			return
		}
		if res.Count != 0 {
			c.AbortWithStatusJSON(
				http.StatusConflict,
				gin.H{
					"error": "an analysis already exists at this location with the same software",
				},
			)
			return
		}

		// Check the input files
		for _, f := range a.InputFiles {
			if err := f.Validate(); err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"error":   "invalid input file entry",
					"details": err.Error(),
					"file":    f,
				})
				return
			} else if f.AnalysisId == uuid.Nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"error":   "analysis id cannot be empty",
					"details": "the analysis id must be defined for input files",
					"file":    f,
				})
				return
			}
		}

		// Check the output files
		for i := range a.OutputFiles {
			// Files should be part of the analysis, and thus the paths should be relative.
			a.OutputFiles[i].IsPartOfAnalysis()
			if err := a.OutputFiles[i].Validate(); err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"error":   "invalid output file entry",
					"details": err.Error(),
					"file":    a.OutputFiles[i],
				})
				return
			}
		}
		if err := a.ResolveOutputFiles(); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":   "invalid output file entry",
				"details": err.Error(),
			})
			return
		}

		if err := db.CreateAnalysis(&a); err != nil {
			c.AbortWithStatusJSON(
				http.StatusInternalServerError,
				gin.H{"error": err.Error(), "when": "adding analysis"},
			)
			return
		}

		c.Set("webhook_message", cleve.WebhookMessageRequest{
			Entity:      &a,
			Message:     "new analysis added",
			MessageType: cleve.MessageStateUpdate,
		})

		c.JSON(http.StatusOK, gin.H{
			"message":     "analysis added",
			"analysis_id": a.AnalysisId,
		})
	}
}

func UpdateAnalysisHandler(db AnalysisGetterSetter) gin.HandlerFunc {
	// TODO: this should be more like the update handler for runs where
	// the updates happen directly on the analysis struct and the whole
	// entry is updated in the database.
	return func(c *gin.Context) {
		analysisId, err := uuid.Parse(c.Param("analysisId"))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid analysis ID", "details": err.Error()})
			return
		}
		stateUpdated := false
		pathUpdated := false
		filesUpdated := false

		var updateRequest struct {
			State cleve.State         `json:"state"`
			Path  string              `json:"path"`
			Files cleve.AnalysisFiles `json:"files"`
		}

		if err := c.BindJSON(&updateRequest); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		a, err := db.Analysis(analysisId)
		if err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
					"error":       "analysis not found",
					"analysis_id": analysisId,
				})
				return
			}
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":   "failed to fetch analysis",
				"details": err,
			})
			return
		}

		if updateRequest.State.IsValid() {
			err := db.SetAnalysisState(analysisId, updateRequest.State)
			if err != nil {
				if err == mongo.ErrNoDocuments {
					c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
						"error":       "analysis not found",
						"analysis_id": analysisId,
					})
					return
				}
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"error":   "failed to set analysis state",
					"details": err,
				})
				return
			}
			stateUpdated = true
		}

		if updateRequest.Path != "" {
			err := db.SetAnalysisPath(analysisId, updateRequest.Path)
			if err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
						"error":       "analysis not found",
						"analysis_id": analysisId,
					})
					return
				}
				if mongo.IsDuplicateKeyError(err) {
					c.AbortWithStatusJSON(http.StatusConflict, gin.H{
						"error":   "conflicting update",
						"details": "an existing analysis has the same path and software",
					})
					return
				}
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
					"error":   "failed to set analysis path",
					"details": err,
				})
				return
			}
			pathUpdated = true
		}

		if len(updateRequest.Files) > 0 {
			for i := range updateRequest.Files {
				// Files should be part of the analysis, and thus the paths should be relative.
				updateRequest.Files[i].IsPartOfAnalysis()
				if err := updateRequest.Files[i].Validate(); err != nil {
					c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
						"error":   "invalid file entry",
						"details": err.Error(),
						"file":    updateRequest.Files[i],
					})
					return
				}
			}
			if err := updateRequest.Files.ResolvePaths(a.Path); err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"error":   "invalid file entry",
					"details": err.Error(),
				})
				return
			}
			err := db.SetAnalysisFiles(analysisId, updateRequest.Files)
			if err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
						"error":       "analysis not found",
						"analysis_id": analysisId,
					})
					return
				}
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
					"error":   "failed to set analysis path",
					"details": err,
				})
				return
			}
			filesUpdated = true
		}

		msg := "analysis updated"
		if !stateUpdated && !pathUpdated && !filesUpdated {
			msg = "nothing updated"
		}

		if stateUpdated {
			c.Set("webhook_message", cleve.WebhookMessageRequest{
				Entity:      a,
				Message:     "analysis state updated",
				MessageType: cleve.MessageStateUpdate,
			})
		}

		c.JSON(http.StatusOK, gin.H{
			"message":       msg,
			"analysis_id":   analysisId,
			"updated_state": stateUpdated,
			"updated_path":  pathUpdated,
			"updated_files": filesUpdated,
		})
	}
}
