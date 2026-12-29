package release

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	migrate "github.com/rubenv/sql-migrate"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"

	"github.com/werf/nelm/v2/pkg/log"
)

const (
	sqlAnnotationsColumn                  = "(SELECT json_object_agg(a.key, a.value)::text FROM nelm_release_annotations_v1 a WHERE a.releaseKey = releases_v1.key AND a.releaseNamespace = releases_v1.namespace AND a.releaseModifiedAt = COALESCE(releases_v1.modifiedAt, 0)) AS annotations"
	sqlAnnotationsTable                   = "nelm_release_annotations_v1"
	sqlCustomLabelsKeyColumn              = "key"
	sqlCustomLabelsReleaseKeyColumn       = "releaseKey"
	sqlCustomLabelsReleaseNamespaceColumn = "releaseNamespace"
	sqlCustomLabelsTable                  = "custom_labels_v1"
	sqlCustomLabelsValueColumn            = "value"
	sqlDialect                            = "postgres"
	sqlReleaseBodyColumn                  = "body"
	sqlReleaseCreatedAtColumn             = "createdAt"
	sqlReleaseKeyColumn                   = "key"
	sqlReleaseModifiedAtColumn            = "modifiedAt"
	sqlReleaseNameColumn                  = "name"
	sqlReleaseNamespaceColumn             = "namespace"
	sqlReleaseOwnerColumn                 = "owner"
	sqlReleaseStatusColumn                = "status"
	sqlReleaseTable                       = "releases_v1"
	sqlReleaseTypeColumn                  = "type"
	sqlReleaseVersionColumn               = "version"
)

var _ storageBackend = (*sqlStorageBackend)(nil)

// The Helm schema declares camelCase columns unquoted, so PostgreSQL reports them lower-case.
type sqlStorageBackend struct {
	db               *sqlx.DB
	statementBuilder sq.StatementBuilderType
}

func newSQLStorageBackend(db *sqlx.DB) *sqlStorageBackend {
	return &sqlStorageBackend{
		db:               db,
		statementBuilder: sq.StatementBuilder.PlaceholderFormat(sq.Dollar),
	}
}

func (b *sqlStorageBackend) create(ctx context.Context, obj *storedObject) error {
	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil {
		return fmt.Errorf("parse version label: %w", err)
	}

	createdAt, err := strconv.ParseInt(obj.Labels[storageLabelCreatedAt], 10, 64)
	if err != nil {
		return fmt.Errorf("parse createdAt label: %w", err)
	}

	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackSQLTransaction(ctx, tx)

	query, args, err := b.statementBuilder.
		Insert(sqlReleaseTable).
		Columns(
			sqlReleaseKeyColumn,
			sqlReleaseTypeColumn,
			sqlReleaseBodyColumn,
			sqlReleaseNameColumn,
			sqlReleaseNamespaceColumn,
			sqlReleaseVersionColumn,
			sqlReleaseStatusColumn,
			sqlReleaseOwnerColumn,
			sqlReleaseCreatedAtColumn,
		).
		Values(
			obj.Key,
			storageObjectType,
			string(obj.Body),
			obj.Labels[storageLabelName],
			obj.Namespace,
			version,
			obj.Labels[storageLabelStatus],
			storageOwner,
			createdAt,
		).
		ToSql()
	if err != nil {
		return fmt.Errorf("build insert release query: %w", err)
	}

	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == pqerror.UniqueViolation {
			return ErrReleaseExists
		}

		return fmt.Errorf("insert release: %w", err)
	}

	for key, value := range withoutSystemLabels(obj.Labels) {
		if err := b.insertCustomLabel(ctx, tx, obj.Namespace, obj.Key, key, value); err != nil {
			return err
		}
	}

	if err := b.replaceAnnotations(ctx, tx, obj); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) delete(ctx context.Context, namespace, key string) error {
	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackSQLTransaction(ctx, tx)

	query, args, err := b.statementBuilder.
		Delete(sqlReleaseTable).
		Where(sq.Eq{sqlReleaseKeyColumn: key, sqlReleaseNamespaceColumn: namespace}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build delete release query: %w", err)
	}

	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("delete release: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get deleted rows count: %w", err)
	}

	if affected == 0 {
		return ErrReleaseNotFound
	}

	query, args, err = b.statementBuilder.
		Delete(sqlCustomLabelsTable).
		Where(sq.Eq{sqlCustomLabelsReleaseKeyColumn: key, sqlCustomLabelsReleaseNamespaceColumn: namespace}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build delete custom labels query: %w", err)
	}

	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("delete custom labels: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) get(ctx context.Context, namespace, key string) (*storedObject, error) {
	query, args, err := b.selectReleases(true).Column(sqlAnnotationsColumn).
		Where(sq.Eq{sqlReleaseKeyColumn: key, sqlReleaseNamespaceColumn: namespace}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build select release query: %w", err)
	}

	var record sqlReleaseRecord
	if err := b.db.GetContext(ctx, &record, query, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrReleaseNotFound
		}

		return nil, fmt.Errorf("select release: %w", err)
	}

	return b.storedObjectWithCustomLabels(ctx, &record)
}

func (b *sqlStorageBackend) insertCustomLabel(ctx context.Context, tx *sqlx.Tx, namespace, key, labelKey, labelValue string) error {
	query, args, err := b.statementBuilder.
		Insert(sqlCustomLabelsTable).
		Columns(
			sqlCustomLabelsReleaseKeyColumn,
			sqlCustomLabelsReleaseNamespaceColumn,
			sqlCustomLabelsKeyColumn,
			sqlCustomLabelsValueColumn,
		).
		Values(key, namespace, labelKey, labelValue).
		ToSql()
	if err != nil {
		return fmt.Errorf("build insert custom label query: %w", err)
	}

	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("insert custom label %q: %w", labelKey, err)
	}

	return nil
}

func (b *sqlStorageBackend) listMetadata(ctx context.Context, namespace, releaseName string, withAnnotations bool) ([]*storedObject, error) {
	return b.selectMetadata(ctx, namespace, releaseName, nil, withAnnotations)
}

func (b *sqlStorageBackend) listWithBodies(ctx context.Context, namespace, releaseName string, versions []int, fn func(obj *storedObject) error) error {
	objects, err := b.selectMetadata(ctx, namespace, releaseName, versions, false)
	if err != nil {
		return err
	}

	if len(objects) == 0 {
		return nil
	}

	// The bodies are read as separate objects; the labels read with the metadata are kept for them.
	customLabels := make(map[string]map[string]string, len(objects))
	for _, obj := range objects {
		customLabels[obj.Key] = withoutSystemLabels(obj.Labels)
	}

	query, args, err := filterSQLReleases(b.selectReleases(true).Column(sqlAnnotationsColumn), namespace, releaseName, versions).
		OrderBy(sqlReleaseVersionColumn + " ASC").
		ToSql()
	if err != nil {
		return fmt.Errorf("build select releases query: %w", err)
	}

	rows, err := b.db.QueryxContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("select releases: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("iterate releases: %w", err)
		}

		var record sqlReleaseRecord
		if err := rows.StructScan(&record); err != nil {
			return fmt.Errorf("scan release: %w", err)
		}

		obj, err := storedObjectFromSQLRecord(&record)
		if err != nil {
			return err
		}

		maps.Copy(obj.Labels, withoutSystemLabels(customLabels[record.Key]))

		if err := fn(obj); err != nil {
			return err
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate releases: %w", err)
	}

	if err := rows.Close(); err != nil {
		return fmt.Errorf("close releases: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) replaceAnnotations(ctx context.Context, tx *sqlx.Tx, obj *storedObject) error {
	query, args, err := b.statementBuilder.Delete(sqlAnnotationsTable).
		Where(sq.Eq{"releaseKey": obj.Key, "releaseNamespace": obj.Namespace}).ToSql()
	if err != nil {
		return fmt.Errorf("build delete annotations query: %w", err)
	}

	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("delete annotations: %w", sqlAnnotationWriteError(err, obj.Namespace))
	}

	if len(obj.Annotations) == 0 {
		return nil
	}

	annotationKeys := slices.Sorted(maps.Keys(obj.Annotations))

	annotationValues := make([]string, 0, len(annotationKeys))
	for _, key := range annotationKeys {
		annotationValues = append(annotationValues, obj.Annotations[key])
	}

	result, err := tx.ExecContext(ctx,
		"INSERT INTO nelm_release_annotations_v1 (releaseKey,releaseNamespace,key,value,releaseModifiedAt) SELECT r.key,r.namespace,a.key,a.value,COALESCE(r.modifiedAt, 0) FROM releases_v1 r CROSS JOIN unnest($3::text[], $4::text[]) AS a(key,value) WHERE r.key = $1 AND r.namespace = $2",
		obj.Key, obj.Namespace, pq.Array(annotationKeys), pq.Array(annotationValues))
	if err != nil {
		return fmt.Errorf("insert annotations: %w", sqlAnnotationWriteError(err, obj.Namespace))
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get inserted annotation rows count: %w", err)
	}

	if affected != int64(len(annotationKeys)) {
		return fmt.Errorf("insert annotations: release row is not visible (inserted %d of %d rows)", affected, len(annotationKeys))
	}

	return nil
}

func (b *sqlStorageBackend) scanLatestCandidates(ctx context.Context, namespace string, selector labels.Selector, withBodies, withAnnotations bool, fn func(obj *storedObject) error) error {
	builder := filterSQLReleases(b.selectReleases(withBodies), namespace, "", nil).
		Options("DISTINCT ON (namespace, name)").
		OrderBy("namespace", "name", "version DESC")
	if selector != nil {
		requirements, selectable := selector.Requirements()
		if !selectable {
			builder = builder.Where("FALSE")
		}

		for _, requirement := range requirements {
			predicate, err := sqlLabelRequirement(requirement)
			if err != nil {
				return fmt.Errorf("build release label selector: %w", err)
			}

			builder = builder.Where(predicate)
		}
	}

	// Drop non-revision rows before DISTINCT ON, or they can hide the real latest revision.
	builder = builder.Where("key = 'sh.helm.release.v1.' || name || '.v' || version")

	const customLabelsColumn = "COALESCE((" +
		"SELECT json_object_agg(c.key, c.value ORDER BY c.ctid)::text " +
		"FROM custom_labels_v1 c " +
		"WHERE c.releaseKey = releases_v1.key AND c.releaseNamespace = releases_v1.namespace" +
		"), '{}') AS custom_labels"

	outer := b.statementBuilder.Select("releases_v1.*", customLabelsColumn).FromSelect(builder, sqlReleaseTable)
	if withAnnotations {
		outer = outer.Column(sqlAnnotationsColumn)
	}

	query, args, err := outer.ToSql()
	if err != nil {
		return fmt.Errorf("build select latest releases query: %w", err)
	}

	rows, err := b.db.QueryxContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("select latest releases: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("read release objects: %w", err)
		}

		var record struct {
			sqlReleaseRecord

			CustomLabels string `db:"custom_labels"`
		}
		if err := rows.StructScan(&record); err != nil {
			return fmt.Errorf("scan release: %w", err)
		}

		var customLabels map[string]string
		if err := json.Unmarshal([]byte(record.CustomLabels), &customLabels); err != nil {
			return fmt.Errorf("decode custom labels of release %q (namespace: %q): %w", record.Key, record.Namespace, err)
		}

		obj, err := storedObjectFromSQLRecord(&record.sqlReleaseRecord)
		if err != nil {
			return err
		}

		maps.Copy(obj.Labels, withoutSystemLabels(customLabels))

		if err := fn(obj); err != nil {
			return err
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate releases: %w", err)
	}

	if err := rows.Close(); err != nil {
		return fmt.Errorf("close releases: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("read release objects: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) selectMetadata(ctx context.Context, namespace, releaseName string, versions []int, withAnnotations bool) ([]*storedObject, error) {
	builder := b.selectReleases(false)
	if withAnnotations {
		builder = builder.Column(sqlAnnotationsColumn)
	}

	query, args, err := filterSQLReleases(builder, namespace, releaseName, versions).ToSql()
	if err != nil {
		return nil, fmt.Errorf("build select releases query: %w", err)
	}

	var records []sqlReleaseRecord
	if err := b.db.SelectContext(ctx, &records, query, args...); err != nil {
		return nil, fmt.Errorf("select releases: %w", err)
	}

	objects := make([]*storedObject, 0, len(records))
	for i := range records {
		obj, err := storedObjectFromSQLRecord(&records[i])
		if err != nil {
			return nil, err
		}

		objects = append(objects, obj)
	}

	if len(objects) == 0 {
		return objects, nil
	}

	keys := make([]string, 0, len(objects))
	for _, obj := range objects {
		keys = append(keys, obj.Key)
	}

	// Custom labels are kept in their own table; a revision read without its body still has them.
	query, args, err = b.statementBuilder.
		Select(sqlCustomLabelsReleaseKeyColumn, sqlCustomLabelsKeyColumn, sqlCustomLabelsValueColumn).
		From(sqlCustomLabelsTable).
		Where(sq.Eq{sqlCustomLabelsReleaseNamespaceColumn: namespace, sqlCustomLabelsReleaseKeyColumn: keys}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build select custom labels query: %w", err)
	}

	var labelRecords []sqlCustomLabelRecord
	if err := b.db.SelectContext(ctx, &labelRecords, query, args...); err != nil {
		return nil, fmt.Errorf("select custom labels: %w", err)
	}

	customLabels := map[string]map[string]string{}
	for _, labelRecord := range labelRecords {
		if customLabels[labelRecord.ReleaseKey] == nil {
			customLabels[labelRecord.ReleaseKey] = map[string]string{}
		}

		customLabels[labelRecord.ReleaseKey][labelRecord.Key] = labelRecord.Value
	}

	for _, obj := range objects {
		maps.Copy(obj.Labels, withoutSystemLabels(customLabels[obj.Key]))
	}

	return objects, nil
}

func (b *sqlStorageBackend) selectReleases(withBody bool) sq.SelectBuilder {
	columns := []string{
		sqlReleaseKeyColumn,
		sqlReleaseNamespaceColumn,
		sqlReleaseNameColumn,
		sqlReleaseVersionColumn,
		sqlReleaseStatusColumn,
		sqlReleaseOwnerColumn,
		sqlReleaseCreatedAtColumn,
		sqlReleaseModifiedAtColumn,
	}

	if withBody {
		columns = append(columns, sqlReleaseBodyColumn)
	}

	return b.statementBuilder.Select(columns...).From(sqlReleaseTable)
}

func (b *sqlStorageBackend) storedObjectWithCustomLabels(ctx context.Context, record *sqlReleaseRecord) (*storedObject, error) {
	query, args, err := b.statementBuilder.
		Select(sqlCustomLabelsKeyColumn, sqlCustomLabelsValueColumn).
		From(sqlCustomLabelsTable).
		Where(sq.Eq{sqlCustomLabelsReleaseKeyColumn: record.Key, sqlCustomLabelsReleaseNamespaceColumn: record.Namespace}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build select custom labels query: %w", err)
	}

	var labelRecords []sqlCustomLabelRecord
	if err := b.db.SelectContext(ctx, &labelRecords, query, args...); err != nil {
		return nil, fmt.Errorf("select custom labels of release %q (namespace: %q): %w", record.Key, record.Namespace, err)
	}

	obj, err := storedObjectFromSQLRecord(record)
	if err != nil {
		return nil, err
	}

	customLabels := map[string]string{}
	for _, labelRecord := range labelRecords {
		customLabels[labelRecord.Key] = labelRecord.Value
	}

	maps.Copy(obj.Labels, withoutSystemLabels(customLabels))

	return obj, nil
}

func (b *sqlStorageBackend) update(ctx context.Context, obj *storedObject) error {
	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil {
		return fmt.Errorf("parse version label: %w", err)
	}

	modifiedAt, err := strconv.ParseInt(obj.Labels[storageLabelModifiedAt], 10, 64)
	if err != nil {
		return fmt.Errorf("parse modifiedAt label: %w", err)
	}

	query, args, err := b.statementBuilder.
		Update(sqlReleaseTable).
		Set(sqlReleaseBodyColumn, string(obj.Body)).
		Set(sqlReleaseNameColumn, obj.Labels[storageLabelName]).
		Set(sqlReleaseVersionColumn, version).
		Set(sqlReleaseStatusColumn, obj.Labels[storageLabelStatus]).
		Set(sqlReleaseOwnerColumn, storageOwner).
		Set(sqlReleaseModifiedAtColumn, modifiedAt).
		Where(sq.Eq{sqlReleaseKeyColumn: obj.Key, sqlReleaseNamespaceColumn: obj.Namespace}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build update release query: %w", err)
	}

	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackSQLTransaction(ctx, tx)

	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update release: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("get updated rows count: %w", err)
	}

	if affected == 0 {
		return ErrReleaseNotFound
	}

	query, args, err = b.statementBuilder.
		Delete(sqlCustomLabelsTable).
		Where(sq.Eq{sqlCustomLabelsReleaseKeyColumn: obj.Key, sqlCustomLabelsReleaseNamespaceColumn: obj.Namespace}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build delete custom labels query: %w", err)
	}

	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("delete custom labels: %w", err)
	}

	for key, value := range withoutSystemLabels(obj.Labels) {
		if err := b.insertCustomLabel(ctx, tx, obj.Namespace, obj.Key, key, value); err != nil {
			return err
		}
	}

	if err := b.replaceAnnotations(ctx, tx, obj); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) updateLabels(ctx context.Context, namespace, key string, labels map[string]string) error {
	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackSQLTransaction(ctx, tx)

	// Lock the release row to serialize with update and delete.
	query, args, err := b.statementBuilder.
		Select(sqlReleaseKeyColumn).
		From(sqlReleaseTable).
		Where(sq.Eq{sqlReleaseKeyColumn: key, sqlReleaseNamespaceColumn: namespace}).
		Suffix("FOR UPDATE").
		ToSql()
	if err != nil {
		return fmt.Errorf("build select release query: %w", err)
	}

	var existingKey string
	if err := tx.GetContext(ctx, &existingKey, query, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrReleaseNotFound
		}

		return fmt.Errorf("select release: %w", err)
	}

	for labelKey, labelValue := range labels {
		query, args, err := b.statementBuilder.
			Delete(sqlCustomLabelsTable).
			Where(sq.Eq{
				sqlCustomLabelsReleaseKeyColumn:       key,
				sqlCustomLabelsReleaseNamespaceColumn: namespace,
				sqlCustomLabelsKeyColumn:              labelKey,
			}).
			ToSql()
		if err != nil {
			return fmt.Errorf("build delete custom label query: %w", err)
		}

		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete custom label %q: %w", labelKey, err)
		}

		if err := b.insertCustomLabel(ctx, tx, namespace, key, labelKey, labelValue); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}

func (b *sqlStorageBackend) validate(_ *storedObject) error {
	return nil
}

type sqlReleaseRecord struct {
	Annotations sql.NullString `db:"annotations"`
	Body        string         `db:"body"`
	CreatedAt   int64          `db:"createdat"`
	Key         string         `db:"key"`
	ModifiedAt  int64          `db:"modifiedat"`
	Name        string         `db:"name"`
	Namespace   string         `db:"namespace"`
	Owner       string         `db:"owner"`
	Status      string         `db:"status"`
	Version     int            `db:"version"`
}

type sqlCustomLabelRecord struct {
	Key        string `db:"key"`
	ReleaseKey string `db:"releasekey"`
	Value      string `db:"value"`
}

func openSQLStorageBackend(ctx context.Context, connectionString string) (*sqlStorageBackend, error) {
	db, err := sqlx.ConnectContext(ctx, sqlDialect, connectionString)
	if err != nil {
		// ConnectContext returns an open handle when only the ping failed.
		if db != nil {
			db.Close()
		}

		return nil, fmt.Errorf("connect to database: %w", err)
	}

	if err := ensureSQLStorageSchema(ctx, db); err != nil {
		db.Close()

		return nil, fmt.Errorf("set up database schema: %w", err)
	}

	return newSQLStorageBackend(db), nil
}

// Skipping applied migrations lets users without DDL privileges use the storage; a local
// MigrationSet avoids sql-migrate globals.
func ensureSQLStorageSchema(ctx context.Context, db *sqlx.DB) error {
	migrations := &migrate.MemoryMigrationSource{
		Migrations: []*migrate.Migration{
			{
				Id: "init",
				Up: []string{
					fmt.Sprintf(`
						CREATE TABLE %s (
							%s VARCHAR(90),
							%s VARCHAR(64) NOT NULL,
							%s TEXT NOT NULL,
							%s VARCHAR(64) NOT NULL,
							%s VARCHAR(64) NOT NULL,
							%s INTEGER NOT NULL,
							%s TEXT NOT NULL,
							%s TEXT NOT NULL,
							%s INTEGER NOT NULL,
							%s INTEGER NOT NULL DEFAULT 0,
							PRIMARY KEY(%s, %s)
						);
						CREATE INDEX ON %s (%s, %s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);

						GRANT ALL ON %s TO PUBLIC;

						ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
					`,
						sqlReleaseTable,
						sqlReleaseKeyColumn,
						sqlReleaseTypeColumn,
						sqlReleaseBodyColumn,
						sqlReleaseNameColumn,
						sqlReleaseNamespaceColumn,
						sqlReleaseVersionColumn,
						sqlReleaseStatusColumn,
						sqlReleaseOwnerColumn,
						sqlReleaseCreatedAtColumn,
						sqlReleaseModifiedAtColumn,
						sqlReleaseKeyColumn,
						sqlReleaseNamespaceColumn,
						sqlReleaseTable,
						sqlReleaseKeyColumn,
						sqlReleaseNamespaceColumn,
						sqlReleaseTable,
						sqlReleaseVersionColumn,
						sqlReleaseTable,
						sqlReleaseStatusColumn,
						sqlReleaseTable,
						sqlReleaseOwnerColumn,
						sqlReleaseTable,
						sqlReleaseCreatedAtColumn,
						sqlReleaseTable,
						sqlReleaseModifiedAtColumn,
						sqlReleaseTable,
						sqlReleaseTable,
					),
				},
				Down: []string{
					fmt.Sprintf(`
						DROP TABLE %s;
					`, sqlReleaseTable),
				},
			},
			{
				Id: "custom_labels",
				Up: []string{
					fmt.Sprintf(`
						CREATE TABLE %s (
							%s VARCHAR(64),
							%s VARCHAR(67),
							%s VARCHAR(%d),
							%s VARCHAR(%d)
						);
						CREATE INDEX ON %s (%s, %s);

						GRANT ALL ON %s TO PUBLIC;
						ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
					`,
						sqlCustomLabelsTable,
						sqlCustomLabelsReleaseKeyColumn,
						sqlCustomLabelsReleaseNamespaceColumn,
						sqlCustomLabelsKeyColumn,
						253+1+63,
						sqlCustomLabelsValueColumn,
						63,
						sqlCustomLabelsTable,
						sqlCustomLabelsReleaseKeyColumn,
						sqlCustomLabelsReleaseNamespaceColumn,
						sqlCustomLabelsTable,
						sqlCustomLabelsTable,
					),
				},
				Down: []string{
					fmt.Sprintf(`
						DELETE TABLE %s;
					`, sqlCustomLabelsTable),
				},
			},
		},
	}

	if !sqlStorageMigrationsApplied(ctx, db, migrations.Migrations, "gorp_migrations") {
		if _, err := (migrate.MigrationSet{}).ExecContext(ctx, db.DB, sqlDialect, migrations, migrate.Up); err != nil {
			return fmt.Errorf("apply migrations: %w", err)
		}
	}

	annotationMigrations := &migrate.MemoryMigrationSource{
		Migrations: []*migrate.Migration{{
			Id: "release_annotations_v1",
			Up: []string{`
				CREATE TABLE nelm_release_annotations_v1 (
					releaseKey TEXT NOT NULL,
					releaseNamespace VARCHAR(67) NOT NULL,
					key TEXT NOT NULL,
					value TEXT NOT NULL,
					releaseModifiedAt BIGINT NOT NULL,
					UNIQUE (releaseNamespace, releaseKey, key),
					FOREIGN KEY (releaseKey, releaseNamespace) REFERENCES releases_v1 (key, namespace) ON DELETE CASCADE
				);
				GRANT SELECT, INSERT, UPDATE, DELETE ON nelm_release_annotations_v1 TO PUBLIC;
				GRANT SELECT ON nelm_migrations TO PUBLIC;
				ALTER TABLE nelm_release_annotations_v1 ENABLE ROW LEVEL SECURITY;
			`},
			Down: []string{"DROP TABLE nelm_release_annotations_v1;"},
		}},
	}
	if !sqlStorageMigrationsApplied(ctx, db, annotationMigrations.Migrations, "nelm_migrations") {
		if _, err := (migrate.MigrationSet{TableName: "nelm_migrations"}).ExecContext(ctx, db.DB, sqlDialect, annotationMigrations, migrate.Up); err != nil {
			return fmt.Errorf("apply annotation migrations: %w", err)
		}
	}

	return nil
}

func filterSQLReleases(builder sq.SelectBuilder, namespace, releaseName string, versions []int) sq.SelectBuilder {
	builder = builder.Where(sq.Eq{sqlReleaseOwnerColumn: storageOwner})

	if namespace != "" {
		builder = builder.Where(sq.Eq{sqlReleaseNamespaceColumn: namespace})
	}

	if releaseName != "" {
		builder = builder.Where(sq.Eq{sqlReleaseNameColumn: releaseName})
	}

	if versions != nil {
		builder = builder.Where(sq.Eq{sqlReleaseVersionColumn: versions})
	}

	return builder
}

func rollbackSQLTransaction(ctx context.Context, tx *sqlx.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		log.FromContext(ctx).Warn(ctx, "Unable to roll back release storage transaction: %s", err)
	}
}

func sqlAnnotationWriteError(err error, namespace string) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == pqerror.InsufficientPrivilege {
		return fmt.Errorf("access to table %q for release namespace %q: check the current role's table privileges and row-level security (RLS) policies: %w", sqlAnnotationsTable, namespace, err)
	}

	return err
}

func sqlLabelRequirement(requirement labels.Requirement) (sq.Sqlizer, error) {
	column := ""
	switch requirement.Key() {
	case storageLabelName:
		column = sqlReleaseNameColumn
	case storageLabelOwner:
		column = sqlReleaseOwnerColumn
	case storageLabelStatus:
		column = sqlReleaseStatusColumn
	case storageLabelVersion:
		column = sqlReleaseVersionColumn + "::text"
	case storageLabelCreatedAt:
		column = sqlReleaseCreatedAtColumn + "::text"
	case storageLabelModifiedAt:
		column = "NULLIF(" + sqlReleaseModifiedAtColumn + ", 0)::text"
	}

	custom := column == ""
	if custom {
		column = "value"
	}

	values := requirement.Values().List()

	var predicate sq.Sqlizer

	negate := false
	switch requirement.Operator() {
	case selection.Equals, selection.DoubleEquals, selection.In:
		predicate = sq.Eq{column: values}
	case selection.NotEquals, selection.NotIn:
		if custom {
			predicate = sq.Eq{column: values}
			negate = true
		} else {
			predicate = sq.Or{sq.Expr(column + " IS NULL"), sq.NotEq{column: values}}
		}
	case selection.Exists:
		predicate = sq.Expr(column + " IS NOT NULL")
	case selection.DoesNotExist:
		if custom {
			predicate = sq.Expr(column + " IS NOT NULL")
			negate = true
		} else {
			predicate = sq.Expr(column + " IS NULL")
		}
	case selection.GreaterThan, selection.LessThan:
		value, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("label %q requires an integer comparison value: %w", requirement.Key(), err)
		}

		operator := ">"
		if requirement.Operator() == selection.LessThan {
			operator = "<"
		}

		// Like Kubernetes, only int64 values match; the guard keeps bad values from failing the query.
		number := fmt.Sprintf(
			"(CASE WHEN %[1]s ~ '^[+-]??[0-9]+$' AND length(regexp_replace(%[1]s, '^[+-]??0*', '')) <= 19 THEN (%[1]s)::numeric END)",
			column,
		)
		predicate = sq.Expr(
			fmt.Sprintf("%[1]s BETWEEN -9223372036854775808 AND 9223372036854775807 AND %[1]s %[2]s ?", number, operator),
			value,
		)
	default:
		return nil, fmt.Errorf("unsupported operator %q for label %q; use equality, set, existence, or integer comparisons", requirement.Operator(), requirement.Key())
	}

	if !custom {
		return predicate, nil
	}

	// ctid only makes duplicates from foreign writers deterministic; it is not write order.
	label := sq.Select(sqlCustomLabelsValueColumn).From(sqlCustomLabelsTable).
		Where("releaseKey = releases_v1.key AND releaseNamespace = releases_v1.namespace").
		Where(sq.Eq{sqlCustomLabelsKeyColumn: requirement.Key()}).OrderBy("ctid DESC").Limit(1)

	match := sq.Select("1").FromSelect(label, "label").Where(predicate)
	if negate {
		return sq.Expr("NOT EXISTS (?)", match), nil
	}

	return sq.Expr("EXISTS (?)", match), nil
}

func sqlStorageMigrationsApplied(ctx context.Context, db *sqlx.DB, migrations []*migrate.Migration, tableName string) bool {
	pending := map[string]struct{}{}
	for _, migration := range migrations {
		pending[migration.Id] = struct{}{}
	}

	records, err := migrate.MigrationSet{TableName: tableName, DisableCreateTable: true}.GetMigrationRecords(db.DB, sqlDialect)
	if err != nil {
		log.FromContext(ctx).Debug(ctx, "Unable to read applied release storage migrations: %s", err)

		return false
	}

	for _, record := range records {
		delete(pending, record.Id)
	}

	return len(pending) == 0
}

func storedObjectFromSQLRecord(record *sqlReleaseRecord) (*storedObject, error) {
	var annotations map[string]string
	if record.Annotations.Valid {
		if err := json.Unmarshal([]byte(record.Annotations.String), &annotations); err != nil {
			return nil, fmt.Errorf("decode annotations of release %q (namespace: %q): %w", record.Key, record.Namespace, err)
		}
	}

	labels := map[string]string{
		storageLabelName:      record.Name,
		storageLabelOwner:     record.Owner,
		storageLabelStatus:    record.Status,
		storageLabelVersion:   strconv.Itoa(record.Version),
		storageLabelCreatedAt: strconv.FormatInt(record.CreatedAt, 10),
	}

	if record.ModifiedAt != 0 {
		labels[storageLabelModifiedAt] = strconv.FormatInt(record.ModifiedAt, 10)
	}

	var body []byte
	if record.Body != "" {
		body = []byte(record.Body)
	}

	return &storedObject{
		Namespace:   record.Namespace,
		Key:         record.Key,
		Labels:      labels,
		Body:        body,
		Annotations: annotations,
	}, nil
}
