package gin

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/gmc-norr/cleve/internal/tests"
	"github.com/gmc-norr/cleve/mongo"
)

var (
	testContainers *tests.TestContainers
	db             *mongo.DB
)

func TestMain(m *testing.M) {
	var err error
	ctx := context.Background()
	testContainers, err = tests.NewTestContainer(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to set up containers: %v", err)
		os.Exit(1)
	}

	db = &mongo.DB{Database: testContainers.MongoClient.Database("cleve")}
	if err := db.Init(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to initialise database: %v", err)
		os.Exit(1)
	}

	exitCode := m.Run()

	if err := testContainers.Cleanup(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: failed to clean up containers: %v", err)
	}

	os.Exit(exitCode)
}
