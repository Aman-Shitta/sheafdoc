package store

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"paperlane/internal/chunk"
)

// IndexedChunk is a chunk of a knowledge base document with its embedding.
type IndexedChunk struct {
	DocID  string      `bson:"doc_id"`
	Chunk  chunk.Chunk `bson:"chunk"`
	Vector []float32   `bson:"vector"`
}

func (m *Mongo) chunks() *mongo.Collection { return m.docs.Database().Collection("kb_chunks") }

// Unindexed lists knowledge base documents whose index is not at signature.
func (m *Mongo) Unindexed(ctx context.Context, signature string) ([]Doc, error) {
	cur, err := m.docs.Find(ctx, bson.M{"request.kb": bson.M{"$nin": bson.A{nil, ""}}, "indexed": bson.M{"$ne": signature}})
	if err != nil {
		return nil, err
	}
	out := []Doc{}
	return out, cur.All(ctx, &out)
}

// SaveIndex replaces a document's indexed chunks and marks it indexed at signature.
func (m *Mongo) SaveIndex(ctx context.Context, docID, signature string, items []IndexedChunk) error {
	if _, err := m.chunks().DeleteMany(ctx, bson.M{"doc_id": docID}); err != nil {
		return err
	}
	if len(items) > 0 {
		if _, err := m.chunks().InsertMany(ctx, items); err != nil {
			return err
		}
	}
	r, err := m.docs.UpdateByID(ctx, docID, bson.M{"$set": bson.M{"indexed": signature}})
	if err == nil && r.MatchedCount == 0 {
		// Deleted while it was being embedded: its text must not outlive it.
		_, err = m.chunks().DeleteMany(ctx, bson.M{"doc_id": docID})
	}
	return err
}

// Index returns the indexed chunks of the given documents.
func (m *Mongo) Index(ctx context.Context, docIDs []string) ([]IndexedChunk, error) {
	cur, err := m.chunks().Find(ctx, bson.M{"doc_id": bson.M{"$in": docIDs}}, options.Find().SetSort(bson.D{{Key: "doc_id", Value: 1}, {Key: "chunk.index", Value: 1}}))
	if err != nil {
		return nil, err
	}
	out := []IndexedChunk{}
	return out, cur.All(ctx, &out)
}
