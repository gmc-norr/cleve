package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/network"
	"github.com/rogpeppe/go-internal/testscript"
	"github.com/testcontainers/testcontainers-go/modules/mongodb"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	DBUser     = "cleve"
	DBPassword = "secret"
)

type TestContainers struct {
	MongoContainer *mongodb.MongoDBContainer
}

func NewTestContainer(ctx context.Context) (*TestContainers, error) {
	mongoContainer, err := mongodb.Run(context.Background(), "mongo:7", mongodb.WithPassword(DBPassword), mongodb.WithUsername(DBUser))
	if err != nil {
		return nil, err
	}
	dsn, err := mongoContainer.ConnectionString(ctx)
	if err != nil {
		return nil, err
	}
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(dsn))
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

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"cleve": Cleve,
	})
}

func TestCleve(t *testing.T) {
	tc, err := NewTestContainer(t.Context())
	if err != nil {
		t.Error(err)
	}
	port, err := tc.GetMongoPort(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	host, err := tc.MongoContainer.Host(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	testscript.Run(t, testscript.Params{
		Dir: "testdata/scripts",
		Setup: func(e *testscript.Env) error {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			dbName := "cleve_" + base64.RawURLEncoding.EncodeToString(b)

			e.Setenv("MONGO_HOST", host)
			e.Setenv("MONGO_PORT", port)
			e.Setenv("MONGO_USER", DBUser)
			e.Setenv("MONGO_PASSWORD", DBPassword)
			e.Setenv("MONGO_DATABASE", dbName)
			return nil
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"replace": replaceCmd,
			"capture": captureCmd,
		},
	})
}

// replaceCmd is a testscript command used to replace a string in a file with
// a specified value. The value can be an environment variable.
func replaceCmd(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: replace OLD NEW FILE")
	}
	path := ts.MkAbs(args[2])
	updated := strings.ReplaceAll(ts.ReadFile(path), args[0], args[1])
	ts.Check(os.WriteFile(path, []byte(updated), 0o644))
}

// captureCmd is a testscript command used to capture a string from a file
// and store the value in an environment variable. The optional last argument
// is what word in the output that should be considered the value. Words
// are found by splitting the file contents on whitespace.
func captureCmd(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 2 || len(args) > 3 {
		ts.Fatalf("usage: capture FILE ENV_VAR [N]")
	}
	var (
		n   int
		err error
	)
	contents := ts.ReadFile(args[0])
	if len(args) == 3 {
		n, err = strconv.Atoi(args[2])
		if err != nil || n <= 0 {
			ts.Fatalf("error: N must be a positive non-zero integer")
		}
	}
	if n != 0 {
		parts := strings.Fields(contents)
		if len(parts) < n {
			ts.Fatalf("error: index %d too large: %v", n, parts)
		}
		ts.Setenv(args[1], strings.TrimSpace(parts[n-1]))
	} else {
		ts.Setenv(args[1], strings.TrimSpace(contents))
	}
}
