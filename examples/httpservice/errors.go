package httpservice

import "github.com/yuqianzhong/quay/errs"

var (
	// ErrInvalidNote 表示笔记请求参数或内容不合法的错误模板。
	ErrInvalidNote = errs.New(40001, errs.InvalidArgument, "invalid note payload")

	// ErrNoteNotFound 表示指定标识的笔记不存在的错误模板。
	ErrNoteNotFound = errs.New(40401, errs.NotFound, "note not found")

	// ErrDuplicateTitle 表示笔记标题已存在冲突的错误模板。
	ErrDuplicateTitle = errs.New(40901, errs.Conflict, "note title already exists")
)
