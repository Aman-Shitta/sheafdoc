package store

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// KB is a knowledge base: documents an account has chosen to keep and search.
type KB struct {
	ID        string    `bson:"_id" json:"kb_id"`
	AccountID string    `bson:"account_id" json:"-"`
	Name      string    `bson:"name" json:"name"`
	CreatedAt time.Time `bson:"created_at" json:"created_at"`
}

func (m *Mongo) kbs() *mongo.Collection { return m.docs.Database().Collection("knowledge_bases") }

func (m *Mongo) SaveKB(ctx context.Context, kb KB) error {
	_, err := m.kbs().InsertOne(ctx, kb)
	return err
}

func (m *Mongo) KB(ctx context.Context, accountID, id string) (kb KB, err error) {
	err = m.kbs().FindOne(ctx, bson.M{"_id": id, "account_id": accountID}).Decode(&kb)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = ErrNotFound
	}
	return
}

func (m *Mongo) KBs(ctx context.Context, accountID string) ([]KB, error) {
	cur, err := m.kbs().Find(ctx, bson.M{"account_id": accountID}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(200))
	if err != nil {
		return nil, err
	}
	out := []KB{}
	return out, cur.All(ctx, &out)
}

func (m *Mongo) DeleteKB(ctx context.Context, accountID, id string) error {
	r, err := m.kbs().DeleteOne(ctx, bson.M{"_id": id, "account_id": accountID})
	if err == nil && r.DeletedCount == 0 {
		return ErrNotFound
	}
	return err
}

// KBDocs lists the documents kept in one knowledge base.
func (m *Mongo) KBDocs(ctx context.Context, accountID, kbID string) ([]Doc, error) {
	cur, err := m.docs.Find(ctx, bson.M{"account_id": accountID, "request.kb": kbID})
	if err != nil {
		return nil, err
	}
	out := []Doc{}
	return out, cur.All(ctx, &out)
}
