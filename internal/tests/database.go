package tests

import (
	"context"
	"fmt"

	"github.com/testcontainers/testcontainers-go/modules/mongodb"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	mongoDatabase = "cleve"
	mongoUser     = "cleve"
	mongoPassword = "secret"
)

type TestContainers struct {
	MongoContainer *mongodb.MongoDBContainer
	MongoClient    *mongo.Client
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
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(dsn))
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, err
	}

	tc := &TestContainers{MongoContainer: mongoContainer}
	if err := tc.setupMongoClient(ctx); err != nil {
		return nil, err
	}

	return tc, nil
}

func (t *TestContainers) setupMongoClient(ctx context.Context) error {
	dsn, err := t.MongoContainer.ConnectionString(ctx)
	if err != nil {
		return err
	}
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(dsn))
	if err != nil {
		return err
	}
	if err := client.Ping(ctx, nil); err != nil {
		return err
	}
	t.MongoClient = client
	return err
}

func (t *TestContainers) MongoDatabase() *mongo.Database {
	return t.MongoClient.Database(mongoDatabase)
}

func (t *TestContainers) ResetMongoDB(ctx context.Context) error {
	database := t.MongoDatabase()
	collectionNames, err := database.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return fmt.Errorf("failed to list collections: %w", err)
	}
	for _, collectionName := range collectionNames {
		collection := database.Collection(collectionName)
		_, err := collection.DeleteMany(ctx, bson.D{})
		if err != nil {
			return fmt.Errorf("failed to delete documents from collection %s: %w", collectionName, err)
		}
	}
	return nil
}

func (t *TestContainers) Cleanup(ctx context.Context) error {
	if t.MongoClient != nil {
		if err := t.MongoClient.Disconnect(ctx); err != nil {
			return err
		}
	}

	if t.MongoContainer != nil {
		if err := t.MongoContainer.Terminate(ctx); err != nil {
			return err
		}
	}

	return nil
}
