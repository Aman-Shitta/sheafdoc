package store

import (
	"bytes"
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"paperlane/internal/layout"
	"paperlane/internal/statement"
)

type Mongo struct {
	client  *mongo.Client
	docs    *mongo.Collection // one per job: request options and summary
	pages   *mongo.Collection // one per page, so large documents stay under 16MB
	schemas *mongo.Collection
	files   *mongo.GridFSBucket
	stmts   *mongo.Collection // transactions of statement jobs, with the user's corrections
}

// Request is what a job was asked to do.
type Request struct {
	Formats    []string `bson:"formats" json:"formats"`
	PageList   []int    `bson:"page_list" json:"page_list"`
	Schema     string   `bson:"schema,omitempty" json:"schema,omitempty"`
	Webhook    string   `bson:"webhook,omitempty" json:"-"`
	Checkpoint string   `bson:"checkpoint,omitempty" json:"checkpoint_id,omitempty"`
	DocType    string   `bson:"doc_type,omitempty" json:"doc_type,omitempty"` // reviewed documents: lab_report, invoice...
	Retry      []int    `bson:"retry,omitempty" json:"-"`                     // pages to read again
	KB         string   `bson:"kb,omitempty" json:"kb_id,omitempty"`          // knowledge base that keeps this document
}

type Doc struct {
	ID         string                   `bson:"_id"` // job id
	AccountID  string                   `bson:"account_id"`
	FileID     string                   `bson:"file_id,omitempty"`
	Request    Request                  `bson:"request"`
	Extraction string                   `bson:"extraction,omitempty"` // JSON string
	Citations  string                   `bson:"citations,omitempty"`  // JSON string
	Original   string                   `bson:"original,omitempty"`   // extraction as read, before any edit
	Boxes      map[string]statement.Box `bson:"boxes,omitempty"`      // by row _id
	Unverified []string                 `bson:"unverified,omitempty"` // rows and fields whose values are not on the page
	ExpiresAt  time.Time                `bson:"expires_at"`
	Indexed    string                   `bson:"indexed,omitempty"` // search index signature, once embedded
}

type Page struct {
	JobID  string         `bson:"job_id"`
	Number int            `bson:"number"`
	Width  int            `bson:"width"`
	Height int            `bson:"height"`
	Raw    string         `bson:"raw"`
	Blocks []layout.Block `bson:"blocks"`
	Status string         `bson:"status,omitempty"` // "failed" when the page could not be read
	Error  string         `bson:"error,omitempty"`
	Tried  int            `bson:"tried,omitempty"` // output limit of the last attempt
}

type Schema struct {
	ID        string    `bson:"_id" json:"schema_id"`
	AccountID string    `bson:"account_id" json:"-"`
	Name      string    `bson:"name" json:"name"`
	Schema    string    `bson:"schema" json:"page_schema"`
	CreatedAt time.Time `bson:"created_at" json:"created_at"`
}

func OpenMongo(ctx context.Context, url, db string) (*Mongo, error) {
	c, err := mongo.Connect(options.Client().ApplyURI(url))
	if err != nil {
		return nil, err
	}
	if err := c.Ping(ctx, nil); err != nil {
		return nil, err
	}
	d := c.Database(db)
	m := &Mongo{client: c, docs: d.Collection("documents"), pages: d.Collection("pages"), schemas: d.Collection("schemas"), files: d.GridFSBucket(), stmts: d.Collection("statements")}
	if _, err := m.pages.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "job_id", Value: 1}, {Key: "number", Value: 1}}, Options: options.Index().SetUnique(true)}); err != nil {
		return nil, err
	}
	if _, err := m.docs.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "expires_at", Value: 1}}}); err != nil {
		return nil, err
	}
	if _, err := m.docs.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "account_id", Value: 1}, {Key: "request.kb", Value: 1}}}); err != nil {
		return nil, err
	}
	if _, err := m.chunks().Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "doc_id", Value: 1}}}); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Mongo) Ping(ctx context.Context) error  { return m.client.Ping(ctx, nil) }
func (m *Mongo) Close(ctx context.Context) error { return m.client.Disconnect(ctx) }

func (m *Mongo) SaveFile(ctx context.Context, name string, data []byte) (string, error) {
	id, err := m.files.UploadFromStream(ctx, name, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	return id.Hex(), nil
}

func (m *Mongo) File(ctx context.Context, id string) ([]byte, error) {
	oid, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return nil, ErrNotFound
	}
	var buf bytes.Buffer
	if _, err := m.files.DownloadToStream(ctx, oid, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (m *Mongo) SaveDoc(ctx context.Context, d Doc) error {
	_, err := m.docs.InsertOne(ctx, d)
	return err
}

func (m *Mongo) Doc(ctx context.Context, accountID, jobID string) (d Doc, err error) {
	err = m.docs.FindOne(ctx, bson.M{"_id": jobID, "account_id": accountID}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = ErrNotFound
	}
	return
}

func (m *Mongo) SetExtraction(ctx context.Context, jobID, extraction, citations string) error {
	_, err := m.docs.UpdateByID(ctx, jobID, bson.M{"$set": bson.M{"extraction": extraction, "citations": citations}})
	return err
}

// SetRecord keeps the extraction as read, and where each row sits on its page.
func (m *Mongo) SetRecord(ctx context.Context, jobID, data string, boxes map[string]statement.Box, unverified []string) error {
	_, err := m.docs.UpdateByID(ctx, jobID, bson.M{"$set": bson.M{"extraction": data, "original": data, "boxes": boxes, "unverified": unverified}})
	return err
}

// SetUnverified keeps the list in step with the data, so lists can show it without the page text.
func (m *Mongo) SetUnverified(ctx context.Context, jobID string, keys []string) error {
	_, err := m.docs.UpdateByID(ctx, jobID, bson.M{"$set": bson.M{"unverified": keys}})
	return err
}

// EditRecord stores a person's corrections.
func (m *Mongo) EditRecord(ctx context.Context, accountID, jobID, data string) error {
	r, err := m.docs.UpdateOne(ctx, bson.M{"_id": jobID, "account_id": accountID}, bson.M{"$set": bson.M{"extraction": data}})
	if err == nil && r.MatchedCount == 0 {
		return ErrNotFound
	}
	return err
}

// Records returns the documents of an account by job id.
func (m *Mongo) Records(ctx context.Context, accountID string, ids []string) (map[string]Doc, error) {
	cur, err := m.docs.Find(ctx, bson.M{"account_id": accountID, "_id": bson.M{"$in": ids}})
	if err != nil {
		return nil, err
	}
	var all []Doc
	if err := cur.All(ctx, &all); err != nil {
		return nil, err
	}
	out := map[string]Doc{}
	for _, d := range all {
		out[d.ID] = d
	}
	return out, nil
}

// SetRetry records which pages the next run of a job should read again.
func (m *Mongo) SetRetry(ctx context.Context, jobID string, pages []int) error {
	// Pages that are read again need embedding again.
	_, err := m.docs.UpdateByID(ctx, jobID, bson.M{"$set": bson.M{"request.retry": pages}, "$unset": bson.M{"indexed": ""}})
	return err
}

func (m *Mongo) SavePage(ctx context.Context, p Page) error {
	_, err := m.pages.ReplaceOne(ctx, bson.M{"job_id": p.JobID, "number": p.Number}, p, options.Replace().SetUpsert(true))
	return err
}

func (m *Mongo) Pages(ctx context.Context, jobID string) ([]Page, error) {
	cur, err := m.pages.Find(ctx, bson.M{"job_id": jobID}, options.Find().SetSort(bson.D{{Key: "number", Value: 1}}))
	if err != nil {
		return nil, err
	}
	out := []Page{}
	return out, cur.All(ctx, &out)
}

// Delete removes a job's document, pages and uploaded file.
func (m *Mongo) Delete(ctx context.Context, d Doc) error {
	if oid, err := bson.ObjectIDFromHex(d.FileID); err == nil {
		// A checkpoint-based extraction shares no file; ignore already-deleted files.
		if err := m.files.Delete(ctx, oid); err != nil && !errors.Is(err, mongo.ErrFileNotFound) {
			return err
		}
	}
	if _, err := m.pages.DeleteMany(ctx, bson.M{"job_id": d.ID}); err != nil {
		return err
	}
	if _, err := m.stmts.DeleteOne(ctx, bson.M{"_id": d.ID}); err != nil {
		return err
	}
	if _, err := m.chunks().DeleteMany(ctx, bson.M{"doc_id": d.ID}); err != nil {
		return err
	}
	_, err := m.docs.DeleteOne(ctx, bson.M{"_id": d.ID})
	return err
}

type Statement struct {
	ID        string                   `bson:"_id"` // job id
	AccountID string                   `bson:"account_id"`
	Data      statement.Statement      `bson:"data"`
	Boxes     map[string]statement.Box `bson:"boxes,omitempty"` // by row id; kept when rows are edited
	UpdatedAt time.Time                `bson:"updated_at"`
}

// SaveStatement stores the transactions and leaves the row boxes alone.
func (m *Mongo) SaveStatement(ctx context.Context, accountID, id string, data statement.Statement) error {
	_, err := m.stmts.UpdateOne(ctx, bson.M{"_id": id, "account_id": accountID},
		bson.M{"$set": bson.M{"data": data, "updated_at": time.Now()}}, options.UpdateOne().SetUpsert(true))
	return err
}

func (m *Mongo) SetBoxes(ctx context.Context, id string, boxes map[string]statement.Box) error {
	_, err := m.stmts.UpdateByID(ctx, id, bson.M{"$set": bson.M{"boxes": boxes}})
	return err
}

func (m *Mongo) Statement(ctx context.Context, accountID, id string) (s Statement, err error) {
	err = m.stmts.FindOne(ctx, bson.M{"_id": id, "account_id": accountID}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = ErrNotFound
	}
	return
}

func (m *Mongo) Statements(ctx context.Context, accountID string, ids []string) (map[string]statement.Statement, error) {
	cur, err := m.stmts.Find(ctx, bson.M{"account_id": accountID, "_id": bson.M{"$in": ids}})
	if err != nil {
		return nil, err
	}
	var all []Statement
	if err := cur.All(ctx, &all); err != nil {
		return nil, err
	}
	out := map[string]statement.Statement{}
	for _, s := range all {
		out[s.ID] = s.Data
	}
	return out, nil
}

func (m *Mongo) Expired(ctx context.Context) ([]Doc, error) {
	cur, err := m.docs.Find(ctx, bson.M{"expires_at": bson.M{"$lt": time.Now()}, "request.kb": bson.M{"$in": bson.A{nil, ""}}}, options.Find().SetLimit(100))
	if err != nil {
		return nil, err
	}
	out := []Doc{}
	return out, cur.All(ctx, &out)
}

func (m *Mongo) SaveSchema(ctx context.Context, s Schema) error {
	_, err := m.schemas.InsertOne(ctx, s)
	return err
}

func (m *Mongo) Schemas(ctx context.Context, accountID string) ([]Schema, error) {
	cur, err := m.schemas.Find(ctx, bson.M{"account_id": accountID}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(200))
	if err != nil {
		return nil, err
	}
	out := []Schema{}
	return out, cur.All(ctx, &out)
}

func (m *Mongo) Schema(ctx context.Context, accountID, id string) (s Schema, err error) {
	err = m.schemas.FindOne(ctx, bson.M{"_id": id, "account_id": accountID}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = ErrNotFound
	}
	return
}

func (m *Mongo) UpdateSchema(ctx context.Context, accountID, id, name, schema string) error {
	r, err := m.schemas.UpdateOne(ctx, bson.M{"_id": id, "account_id": accountID}, bson.M{"$set": bson.M{"name": name, "schema": schema}})
	if err == nil && r.MatchedCount == 0 {
		return ErrNotFound
	}
	return err
}

func (m *Mongo) DeleteSchema(ctx context.Context, accountID, id string) error {
	r, err := m.schemas.DeleteOne(ctx, bson.M{"_id": id, "account_id": accountID})
	if err == nil && r.DeletedCount == 0 {
		return ErrNotFound
	}
	return err
}

// Failed reports a page that could not be read.
func (p Page) Failed() bool { return p.Status == "failed" }
