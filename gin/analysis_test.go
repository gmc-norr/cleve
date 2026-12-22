package gin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gmc-norr/cleve"
	"github.com/gmc-norr/cleve/mock"
	"github.com/gmc-norr/cleve/mongo"
	"github.com/google/uuid"
)

func TestDuplicateAnalysisPath(t *testing.T) {
	gin.SetMode("test")

	if err := testContainers.ResetMongoDB(t.Context()); err != nil {
		t.Fatalf("failed to reset mongo database: %v", err)
	}

	analysis1 := map[string]any{
		"run_id":           "run1",
		"path":             "/path/to/analysis1",
		"state":            cleve.StatePending,
		"software":         "pipelinus_maximus",
		"software_version": "1.0.0",
	}
	analysis2 := map[string]any{
		"run_id":           "run2",
		"path":             "/path/to/analysis2",
		"state":            cleve.StatePending,
		"software":         "pipelinus_maximus",
		"software_version": "1.0.0",
	}

	analysis1JSON, err := json.Marshal(analysis1)
	if err != nil {
		t.Fatal(err)
	}
	analysis2JSON, err := json.Marshal(analysis2)
	if err != nil {
		t.Fatal(err)
	}

	// Add both analyses to the database
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/analyses", bytes.NewBuffer(analysis1JSON))
	ctx.Request.Header.Set("Content-Type", "application/json")
	AddAnalysisHandler(db)(ctx)
	if w.Result().StatusCode != http.StatusOK {
		t.Fatalf("adding analysis 1: expected status %d, got %d", http.StatusOK, w.Result().StatusCode)
	}

	type addResponse struct {
		UUID uuid.UUID `json:"analysis_id"`
	}

	analysis1AddResponse := addResponse{}
	decoder := json.NewDecoder(w.Result().Body)
	if err := decoder.Decode(&analysis1AddResponse); err != nil {
		t.Fatal(err)
	}

	w = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/analyses", bytes.NewBuffer(analysis2JSON))
	ctx.Request.Header.Set("Content-Type", "application/json")
	AddAnalysisHandler(db)(ctx)
	if w.Result().StatusCode != http.StatusOK {
		t.Fatalf("adding analysis 2: expected status %d, got %d", http.StatusOK, w.Result().StatusCode)
	}

	analysis2AddResponse := addResponse{}
	decoder = json.NewDecoder(w.Result().Body)
	if err := decoder.Decode(&analysis2AddResponse); err != nil {
		t.Fatal(err)
	}

	// Set the path for analysis 2 to the path of analysis 1
	updateData, _ := json.Marshal(map[string]any{
		"path": analysis1["path"],
	})

	w = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/analyses/%s", analysis2AddResponse.UUID), bytes.NewBuffer(updateData))
	ctx.Params = append(ctx.Params, gin.Param{Key: "analysisId", Value: analysis2AddResponse.UUID.String()})
	ctx.Request.Header.Set("Content-Type", "application/json")
	UpdateAnalysisHandler(db)(ctx)
	body, _ := io.ReadAll(w.Result().Body)
	t.Logf("updating analysis 2, status: %s, body: %s", w.Result().Status, string(body))
	if w.Result().StatusCode != http.StatusConflict {
		t.Fatalf("updating analysis 2: expected status %d, got %d", http.StatusConflict, w.Result().StatusCode)
	}
}

func getWebhookMessage(t *testing.T, ctx *gin.Context) (cleve.WebhookMessage, bool) {
	rawMsg, ok := ctx.Keys["webhook_message"]
	if !ok {
		return cleve.WebhookMessage{}, false
	}
	msg, ok := rawMsg.(cleve.WebhookMessageRequest)
	if !ok {
		t.Error("unexpected webhook message type")
		return cleve.WebhookMessage{}, false
	}
	switch e := msg.Entity.(type) {
	case *cleve.Run:
		return cleve.NewRunMessage(e, msg.Message, msg.MessageType), true
	case *cleve.Analysis:
		return cleve.NewAnalysisMessage(e, msg.Message, msg.MessageType), true
	default:
		t.Error("invalid message entity")
		return cleve.WebhookMessage{}, false
	}
}

func TestUpdateAnalysisWithDB(t *testing.T) {
	gin.SetMode("test")

	if err := testContainers.ResetMongoDB(t.Context()); err != nil {
		t.Fatalf("failed to reset mongo database: %v", err)
	}

	// Add a new analysis with state pending
	w := httptest.NewRecorder()
	addParams := map[string]any{
		"path":             "/path/to/run1/analysis",
		"run_id":           "run1",
		"state":            "pending",
		"software":         "SuperAnalysis",
		"software_version": "1.0.0",
	}
	ctx, _ := gin.CreateTestContext(w)
	body, err := json.Marshal(addParams)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Request = httptest.NewRequest("POST", "/api/analyses", bytes.NewBuffer(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	AddAnalysisHandler(db)(ctx)
	if w.Result().StatusCode != http.StatusOK {
		t.Errorf("expected HTTP %d, got HTTP %d", http.StatusOK, w.Result().StatusCode)
	}
	addResult := make(map[string]string)
	decoder := json.NewDecoder(w.Body)
	if err := decoder.Decode(&addResult); err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", addResult)
	analysisID, ok := addResult["analysis_id"]
	if !ok {
		t.Fatal("got no analysis id")
	}

	// Check that the webhook message contains the correct information
	msg, ok := getWebhookMessage(t, ctx)
	if !ok {
		t.Error("failed to get webhook message")
	}
	t.Logf("%+v", msg)
	if msg.State != cleve.StatePending {
		t.Errorf("expected state in message to be %s, got %s", cleve.StatePending, msg.State)
	}

	// Update path and output files
	analysisDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(analysisDir, "alignment"), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Create(filepath.Join(analysisDir, "alignment", "sample1.bam")); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	updateParams := map[string]any{
		"path": analysisDir,
		"files": []map[string]string{
			{
				"type":      "bam",
				"path":      "alignment/sample1.bam",
				"level":     "sample",
				"parent_id": "sample1",
			},
		},
	}
	ctx, _ = gin.CreateTestContext(w)
	body, err = json.Marshal(updateParams)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Request = httptest.NewRequest("PATCH", fmt.Sprintf("/api/analyses/%s", analysisID), bytes.NewBuffer(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Params = append(ctx.Params, gin.Param{Key: "analysisId", Value: analysisID})
	UpdateAnalysisHandler(db)(ctx)
	if w.Result().StatusCode != http.StatusOK {
		t.Errorf("expected HTTP %d, got HTTP %d", http.StatusOK, w.Result().StatusCode)
	}
	updateResult := make(map[string]any)
	decoder = json.NewDecoder(w.Body)
	if err := decoder.Decode(&updateResult); err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", updateResult)

	// This should not trigger a webhook message
	_, ok = getWebhookMessage(t, ctx)
	if ok {
		t.Error("expected no webhook message, but got one")
	}

	// Check that the paths are correct
	dbAnalysis, err := db.Analysis(uuid.MustParse(analysisID))
	if err != nil {
		t.Fatal(err)
	}
	if dbAnalysis.Path != analysisDir {
		t.Errorf("expected analysis path to be %s, got %s", analysisDir, dbAnalysis.Path)
	}
	if len(dbAnalysis.OutputFiles) != 1 {
		t.Errorf("expected one output file, got %d", len(dbAnalysis.OutputFiles))
	} else if dbAnalysis.OutputFiles[0].Path != "alignment/sample1.bam" {
		t.Errorf("expected bam path to be %s, got %s", "alignment/sample1.bam", dbAnalysis.OutputFiles[0].Path)
	}

	// Update the state of the analysis to ready
	w = httptest.NewRecorder()
	updateParams = map[string]any{
		"state": "ready",
	}
	ctx, _ = gin.CreateTestContext(w)
	body, err = json.Marshal(updateParams)
	if err != nil {
		t.Fatal(err)
	}
	ctx.Request = httptest.NewRequest("PATCH", fmt.Sprintf("/api/analyses/%s", analysisID), bytes.NewBuffer(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Params = append(ctx.Params, gin.Param{Key: "analysisId", Value: analysisID})
	UpdateAnalysisHandler(db)(ctx)
	if w.Result().StatusCode != http.StatusOK {
		t.Errorf("expected HTTP %d, got HTTP %d", http.StatusOK, w.Result().StatusCode)
	}
	updateResult = make(map[string]any)
	decoder = json.NewDecoder(w.Body)
	if err := decoder.Decode(&updateResult); err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", updateResult)

	// Check that the webhook message contains the correct information
	msg, ok = getWebhookMessage(t, ctx)
	if !ok {
		t.Error("failed to get webhook message")
	}
	t.Logf("%+v", msg)
	if msg.State != cleve.StateReady {
		t.Errorf("expected state in message to be %s, got %s", cleve.StateReady, msg.State)
	}

	// Check that the state in the database is correct
	dbAnalysis, err = db.Analysis(uuid.MustParse(analysisID))
	if err != nil {
		t.Fatal(err)
	}
	if dbAnalysis.StateHistory.LastState() != cleve.StateReady {
		t.Errorf("expected last state to be %s, found %s", cleve.StateReady, dbAnalysis.StateHistory.LastState())
	}
}

func TestAddAnalysis(t *testing.T) {
	gin.SetMode("test")
	tmpdir := t.TempDir()
	testcases := []struct {
		name   string
		exists bool
		data   []byte
		code   int
		error  bool
	}{
		{
			name:   "analysis without files",
			exists: false,
			data:   fmt.Appendf([]byte{}, `{"path": "%s/analysis1", "run_id": "run1", "state": "ready", "software": "software1", "software_version": "1.0.0"}`, tmpdir),
			code:   http.StatusOK,
			error:  false,
		},
		{
			name:   "analysis with output files",
			exists: false,
			data:   fmt.Appendf([]byte{}, `{"path": "%s/analysis1", "run_id": "run1", "state": "ready", "software": "software1", "software_version": "1.0.0", "output_files": [{"path": "fastq/sample1_1.fastq.gz", "type": "fastq", "level": "sample", "parent_id": "sample1"}, {"path": "fastq/sample1_2.fastq.gz", "type": "fastq", "level": "sample", "parent_id": "sample1"}]}`, tmpdir),
			code:   http.StatusOK,
			error:  false,
		},
	}

	// Create mock files
	fq1 := filepath.Join(tmpdir, "analysis1/fastq/sample1_1.fastq.gz")
	fq2 := filepath.Join(tmpdir, "analysis1/fastq/sample1_2.fastq.gz")
	if err := os.MkdirAll(filepath.Dir(fq1), 0o777); err != nil {
		t.Fatal(err)
	}
	f1, err := os.Create(fq1)
	if err != nil {
		t.Fatal(err)
	}
	_ = f1.Close()
	f2, err := os.Create(fq2)
	if err != nil {
		t.Fatal(err)
	}
	_ = f2.Close()

	for _, c := range testcases {
		t.Run(c.name, func(t *testing.T) {
			gs := mock.AnalysisGetterSetter{}
			gs.CreateAnalysisFn = func(a *cleve.Analysis) error {
				if c.error {
					return fmt.Errorf("an error occurred")
				}
				return nil
			}
			gs.AnalysisFn = func(s1 uuid.UUID, s2 ...string) (*cleve.Analysis, error) {
				if c.exists {
					return &cleve.Analysis{}, nil
				}
				return nil, mongo.ErrNoDocuments
			}
			gs.AnalysesFn = func(filter cleve.AnalysisFilter) (cleve.AnalysisResult, error) {
				if c.exists {
					return cleve.AnalysisResult{PaginationMetadata: cleve.PaginationMetadata{Page: 1, Count: 1}}, nil
				}
				return cleve.AnalysisResult{PaginationMetadata: cleve.PaginationMetadata{Page: 1, Count: 0}}, nil
			}
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)

			ctx.Request = httptest.NewRequest(http.MethodPost, "/analyses", bytes.NewBuffer(c.data))
			ctx.Request.Header.Set("Content-Type", "application/json")

			AddAnalysisHandler(&gs)(ctx)

			if w.Code != c.code {
				t.Errorf("expected status code %d, got %d: %s", c.code, w.Code, w.Body)
			}
		})
	}
}

func TestUpdateAnalysis(t *testing.T) {
	tmpdir := t.TempDir()
	gin.SetMode("test")
	testcases := []struct {
		name             string
		existingAnalysis *cleve.Analysis
		exists           bool
		pathUpdated      bool
		stateUpdated     bool
		filesUpdated     bool
		outputFiles      []string
		data             []byte
		code             int
	}{
		{
			name: "update analysis state",
			existingAnalysis: &cleve.Analysis{
				AnalysisId:   uuid.New(),
				Path:         "/path/to/analysis1",
				StateHistory: cleve.StateHistory{cleve.TimedRunState{State: cleve.StatePending, Time: time.Now()}},
			},
			exists:       true,
			stateUpdated: true,
			data:         []byte(`{"state": "ready"}`),
			code:         http.StatusOK,
		},
		{
			name: "update analysis path",
			existingAnalysis: &cleve.Analysis{
				AnalysisId:   uuid.New(),
				Path:         "/path/to/analysis1",
				StateHistory: cleve.StateHistory{cleve.TimedRunState{State: cleve.StatePending, Time: time.Now()}},
			},
			exists:      true,
			pathUpdated: true,
			data:        []byte(`{"path": "/new/path/to/analysis1"}`),
			code:        http.StatusOK,
		},
		{
			name: "update analysis files (relative paths)",
			existingAnalysis: &cleve.Analysis{
				AnalysisId:   uuid.New(),
				Path:         filepath.Join(tmpdir, "analysis1"),
				StateHistory: cleve.StateHistory{cleve.TimedRunState{State: cleve.StatePending, Time: time.Now()}},
			},
			exists:       true,
			filesUpdated: true,
			outputFiles: []string{
				filepath.Join(tmpdir, "analysis1/output/sample1.tsv"),
			},
			data: []byte(`{"files": [{"path": "output/sample1.tsv", "level": "sample", "parent_id": "analysis1", "type": "text"}]}`),
			code: http.StatusOK,
		},
		{
			name: "update analysis files (invalid path)",
			existingAnalysis: &cleve.Analysis{
				AnalysisId:   uuid.New(),
				Path:         filepath.Join(tmpdir, "analysis1"),
				StateHistory: cleve.StateHistory{cleve.TimedRunState{State: cleve.StatePending, Time: time.Now()}},
			},
			exists: true,
			data:   []byte(`{"files": [{"path": "../output/sample1.tsv", "level": "sample", "parent_id": "sample1", "type": "text"}]}`),
			code:   http.StatusBadRequest,
		},
	}

	for _, c := range testcases {
		t.Run(c.name, func(t *testing.T) {
			for _, path := range c.outputFiles {
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				_ = f.Close()
				defer func() {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}()
			}
			gs := mock.AnalysisGetterSetter{}
			gs.AnalysisFn = func(s1 uuid.UUID, s2 ...string) (*cleve.Analysis, error) {
				if !c.exists {
					return nil, mongo.ErrNoDocuments
				}
				return c.existingAnalysis, nil
			}
			gs.CreateAnalysisFn = func(a *cleve.Analysis) error {
				return nil
			}
			gs.UpdateAnalysisFn = func(a *cleve.Analysis) error {
				return nil
			}
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)

			ctx.Request = httptest.NewRequest(http.MethodPatch, "/analyses/analysis1", bytes.NewBuffer(c.data))
			ctx.Params = append(ctx.Params, gin.Param{Key: "analysisId", Value: c.existingAnalysis.AnalysisId.String()})
			ctx.Request.Header.Set("Content-Type", "application/json")

			UpdateAnalysisHandler(&gs)(ctx)

			if w.Code != c.code {
				t.Errorf("expected status code %d, got %d: %s", c.code, w.Code, w.Body)
			}

			res := make(map[string]any)
			decoder := json.NewDecoder(w.Body)
			if err := decoder.Decode(&res); err != nil {
				t.Fatal(err)
			}

			if stateUpdated, ok := res["state_updated"].(bool); ok && stateUpdated != c.stateUpdated {
				t.Errorf("state updated: %t, expected it: %t", stateUpdated, c.stateUpdated)
			}

			if pathUpdated, ok := res["path_updated"].(bool); ok && pathUpdated != c.pathUpdated {
				t.Errorf("path updated: %t, expected it: %t", pathUpdated, c.pathUpdated)
			}

			if filesUpdated, ok := res["state_updated"].(bool); ok && filesUpdated != c.filesUpdated {
				t.Errorf("files updated: %t, expected it: %t", filesUpdated, c.filesUpdated)
			}
		})
	}
}
