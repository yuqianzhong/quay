package httpservice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
)

const mysqlErrDupEntry uint16 = 1062

// Note 表示示例服务管理的笔记领域实体。
type Note struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Tag       string    `json:"tag"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateNoteInput 表示创建笔记时传入的业务输入参数。
type CreateNoteInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
}

// NoteStore 定义示例服务的笔记持久化接口。
type NoteStore interface {
	Create(ctx context.Context, input CreateNoteInput) (*Note, error)
	Get(ctx context.Context, id int64) (*Note, error)
	List(ctx context.Context) ([]Note, error)
}

// OpenMySQL 根据数据库配置建立并验证 MySQL 连接池，自动启用 parseTime=true。
func OpenMySQL(ctx context.Context, cfg DatabaseConfig) (*sql.DB, error) {
	parsed, err := mysql.ParseDSN(cfg.DSN.Value())
	if err != nil {
		return nil, fmt.Errorf("httpservice: parse mysql dsn: %w", err)
	}
	parsed.ParseTime = true

	db, err := sql.Open("mysql", parsed.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("httpservice: open mysql connection: %w", err)
	}
	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("httpservice: ping mysql: %w", err)
	}
	return db, nil
}

// MySQLNoteStore 是基于 database/sql 与 MySQL 驱动实现的 NoteStore，支持并发安全访问。
type MySQLNoteStore struct {
	db *sql.DB
}

// NewMySQLNoteStore 使用调用方管理的 *sql.DB 构造 MySQLNoteStore。
func NewMySQLNoteStore(db *sql.DB) *MySQLNoteStore {
	return &MySQLNoteStore{db: db}
}

// Create 向 MySQL notes 表写入一条新笔记；标题唯一索引冲突时返回包装后的 ErrDuplicateTitle。
func (s *MySQLNoteStore) Create(ctx context.Context, input CreateNoteInput) (*Note, error) {
	res, err := s.db.ExecContext(
		ctx,
		"INSERT INTO notes (title, body, tag) VALUES (?, ?, ?)",
		input.Title,
		input.Body,
		input.Tag,
	)
	if err != nil {
		if mysqlErr, ok := errors.AsType[*mysql.MySQLError](err); ok && mysqlErr.Number == mysqlErrDupEntry {
			return nil, fmt.Errorf("insert note %q: %w", input.Title, ErrDuplicateTitle.Wrap(err))
		}
		return nil, fmt.Errorf("insert note: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read inserted note id: %w", err)
	}
	return s.Get(ctx, id)
}

// Get 按主键查询单条笔记；记录不存在时返回经 fmt.Errorf 包装后的 ErrNoteNotFound。
func (s *MySQLNoteStore) Get(ctx context.Context, id int64) (*Note, error) {
	var n Note
	err := s.db.QueryRowContext(
		ctx,
		"SELECT id, title, body, tag, created_at FROM notes WHERE id = ?",
		id,
	).Scan(&n.ID, &n.Title, &n.Body, &n.Tag, &n.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("query note %d: %w", id, ErrNoteNotFound.Wrap(err))
		}
		return nil, fmt.Errorf("query note %d: %w", id, err)
	}
	return &n, nil
}

// List 按主键升序查询全部笔记列表。
func (s *MySQLNoteStore) List(ctx context.Context) ([]Note, error) {
	rows, err := s.db.QueryContext(
		ctx,
		"SELECT id, title, body, tag, created_at FROM notes ORDER BY id ASC",
	)
	if err != nil {
		return nil, fmt.Errorf("list notes: %w", err)
	}
	defer rows.Close()

	notes := make([]Note, 0)
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.Title, &n.Body, &n.Tag, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan note: %w", err)
		}
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notes: %w", err)
	}
	return notes, nil
}

// MemoryNoteStore 是基于内存实现的并发安全 NoteStore，用于无数据库场景的 HTTP 端到端测试。
type MemoryNoteStore struct {
	mu     sync.RWMutex
	nextID int64
	notes  []Note
	titles map[string]struct{}
}

// NewMemoryNoteStore 创建初始化完成的 MemoryNoteStore 实例。
func NewMemoryNoteStore() *MemoryNoteStore {
	return &MemoryNoteStore{
		nextID: 1,
		notes:  make([]Note, 0),
		titles: make(map[string]struct{}),
	}
}

// Create 在内存中写入一条新笔记；标题重复时返回包装后的 ErrDuplicateTitle。
func (s *MemoryNoteStore) Create(_ context.Context, input CreateNoteInput) (*Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.titles[input.Title]; exists {
		return nil, fmt.Errorf("insert note %q: %w", input.Title, ErrDuplicateTitle)
	}

	note := Note{
		ID:        s.nextID,
		Title:     input.Title,
		Body:      input.Body,
		Tag:       input.Tag,
		CreatedAt: time.Now().UTC(),
	}
	s.nextID++
	s.titles[input.Title] = struct{}{}
	s.notes = append(s.notes, note)
	cp := note
	return &cp, nil
}

// Get 按主键从内存查找笔记；不存在时返回经 fmt.Errorf 包装后的 ErrNoteNotFound。
func (s *MemoryNoteStore) Get(_ context.Context, id int64) (*Note, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, n := range s.notes {
		if n.ID == id {
			cp := n
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("query note %d: %w", id, ErrNoteNotFound)
}

// List 返回当前内存中按主键升序排列的全部笔记副本。
func (s *MemoryNoteStore) List(_ context.Context) ([]Note, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return slices.Clone(s.notes), nil
}
