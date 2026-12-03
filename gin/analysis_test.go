package gin

import (
	"bytes"
	"context"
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
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go/modules/mongodb"
	mongoDriver "go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	mongoUser     = "cleve"
	mongoPassword = "secret"
)

type TestContainers struct {
	MongoContainer *mongodb.MongoDBContainer
}

func NewTestContainer(ctx context.Context) (*TestContainers, error) {
	mongoContainer, err := mongodb.Run(ctx, "mongo:7", mongodb.WithUsername(mongoUser), mongodb.WithPassword(mongoPassword))
	if err != nil {
		return nil, err
	}
	dsn, err := mongoContainer.ConnectionString(ctx)
	if err != nil {
		return nil, err
	}
	client, err := mongoDriver.Connect(ctx, options.Client().ApplyURI(dsn))
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, err
	}
	return &TestContainers{MongoContainer: mongoContainer}, nil
}

func (t *TestContainers) GetMongoPort(ctx context.Context) (string, error) {
	res, err := t.MongoContainer.Inspect(ctx)
	if err != nil {
		return "", err
	}
	mongoPort, _ := network.PortFrom(27017, "tcp")
	portBindings := res.NetworkSettings.Ports[mongoPort]
	if len(portBindings) == 0 {
		return "", fmt.Errorf("failed to get mongo testcontainer port")
	}
	return portBindings[0].HostPort, nil
}

func (t *TestContainers) MongoClient(ctx context.Context) (*mongoDriver.Client, error) {
	dsn, err := t.MongoContainer.ConnectionString(ctx)
	if err != nil {
		return nil, err
	}
	client, err := mongoDriver.Connect(ctx, options.Client().ApplyURI(dsn))
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, err
	}
	return client, err
}

func TestDuplicateAnalysisPath(t *testing.T) {
	gin.SetMode("test")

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

	tc, err := NewTestContainer(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	mongoClient, err := tc.MongoClient(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	db := mongo.DB{Database: mongoClient.Database("cleve")}
	if err := db.Init(t.Context()); err != nil {
		t.Fatal(err)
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
		t.Fatalf("updating analysis 2: expected status %d, got %d", http.StatusOK, w.Result().StatusCode)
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
			gs.SetAnalysisPathFn = func(uuid.UUID, string) error {
				return nil
			}
			gs.SetAnalysisStateFn = func(uuid.UUID, cleve.State) error {
				return nil
			}
			gs.SetAnalysisFilesFn = func(uuid.UUID, []cleve.AnalysisFile) error {
				return nil
			}
			gs.CreateAnalysisFn = func(a *cleve.Analysis) error {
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

			if c.stateUpdated != gs.SetAnalysisStateInvoked {
				t.Errorf("state updated: %t, expected it: %t", gs.SetAnalysisStateInvoked, c.stateUpdated)
			}

			if c.pathUpdated != gs.SetAnalysisPathInvoked {
				t.Errorf("path updated: %t, expected it: %t", gs.SetAnalysisPathInvoked, c.pathUpdated)
			}

			if c.filesUpdated != gs.SetAnalysisFilesInvoked {
				t.Errorf("files updated: %t, expected it: %t", gs.SetAnalysisFilesInvoked, c.filesUpdated)
			}
		})
	}
}
