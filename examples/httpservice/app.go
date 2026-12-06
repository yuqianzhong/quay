package httpservice

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/yuqianzhong/quay/httpx"
)

// NewRouter 使用原生 chi.Router 注册示例服务的笔记 REST 路由，并通过 ErrorHandler 统一映射业务错误。
// 当 logger 为 nil 时回退使用 slog.Default()；当 eh 为 nil 时基于 logger 构造默认 ErrorHandler。
func NewRouter(store NoteStore, logger *slog.Logger, eh *httpx.ErrorHandler) chi.Router {
	if logger == nil {
		logger = slog.Default()
	}
	if eh == nil {
		eh = httpx.NewErrorHandler(httpx.WithLogger(logger))
	}

	r := chi.NewRouter()
	r.Route("/api/v1/notes", func(r chi.Router) {
		r.Post("/", eh.Handle(createNoteHandler(store, logger)))
		r.Get("/", eh.Handle(listNotesHandler(store, logger)))
		r.Get("/{id}", eh.Handle(getNoteHandler(store, logger)))
	})
	return r
}

func createNoteHandler(store NoteStore, logger *slog.Logger) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var input CreateNoteInput
		if err := httpx.DecodeJSON(r, &input); err != nil {
			return err
		}

		input.Title = strings.TrimSpace(input.Title)
		input.Body = strings.TrimSpace(input.Body)
		input.Tag = strings.TrimSpace(input.Tag)

		var validationErrs []error
		if input.Title == "" {
			validationErrs = append(validationErrs, ErrInvalidNote.WithMessage("title is required"))
		}
		if input.Body == "" {
			validationErrs = append(validationErrs, ErrInvalidNote.WithMessage("body is required"))
		}
		if len(validationErrs) > 0 {
			return errors.Join(validationErrs...)
		}

		note, err := store.Create(r.Context(), input)
		if err != nil {
			return err
		}

		logger.InfoContext(
			r.Context(),
			"note created",
			slog.Int64("note_id", note.ID),
			slog.String("title", note.Title),
		)
		return httpx.WriteJSON(w, http.StatusCreated, note)
	}
}

func listNotesHandler(store NoteStore, logger *slog.Logger) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		notes, err := store.List(r.Context())
		if err != nil {
			return err
		}

		logger.InfoContext(
			r.Context(),
			"notes listed",
			slog.Int("count", len(notes)),
		)
		return httpx.WriteJSON(w, http.StatusOK, notes)
	}
}

func getNoteHandler(store NoteStore, logger *slog.Logger) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		rawID := chi.URLParam(r, "id")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			return ErrInvalidNote.WithMessage("invalid note id")
		}

		note, err := store.Get(r.Context(), id)
		if err != nil {
			return err
		}

		logger.InfoContext(
			r.Context(),
			"note fetched",
			slog.Int64("note_id", note.ID),
		)
		return httpx.WriteJSON(w, http.StatusOK, note)
	}
}
