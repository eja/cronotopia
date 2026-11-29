// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package corpus

import (
	"fmt"

	"cronotopia/vfs"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

type ArticleResult struct {
	ID       int                    `json:"id"`
	Title    string                 `json:"title,omitempty"`
	EntityID int                    `json:"entity_id,omitempty"`
	Sections []ArticleResultSection `json:"sections,omitempty"`
}

type ArticleResultSection struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

func GetArticle(conn *sqlite.Conn, articleID int) (ArticleResult, error) {
	artSchema := vfs.TableSchema(conn, "articles")
	secSchema := vfs.TableSchema(conn, "sections")

	var res ArticleResult
	var found bool

	err := sqlitex.Execute(conn, fmt.Sprintf(`SELECT id, entity_id, title FROM %s.articles WHERE id = ? LIMIT 1`, artSchema), &sqlitex.ExecOptions{
		Args: []any{articleID},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			res.ID = int(stmt.ColumnInt64(0))
			res.EntityID = int(stmt.ColumnInt64(1))
			res.Title = stmt.ColumnText(2)
			found = true
			return nil
		},
	})
	if err != nil {
		return ArticleResult{}, err
	}
	if !found {
		return ArticleResult{}, fmt.Errorf("article not found")
	}

	err = sqlitex.Execute(conn, fmt.Sprintf(`
		SELECT id, title, content
		FROM %s.sections
		WHERE article_id = ?
		ORDER BY id ASC
	`, secSchema), &sqlitex.ExecOptions{
		Args: []any{articleID},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			res.Sections = append(res.Sections, ArticleResultSection{
				ID:      int(stmt.ColumnInt64(0)),
				Title:   stmt.ColumnText(1),
				Content: stmt.ColumnText(2),
			})
			return nil
		},
	})
	if err != nil {
		return ArticleResult{}, err
	}

	return res, nil
}

func GetArticleByEntity(conn *sqlite.Conn, entityID int) (ArticleResult, error) {
	artSchema := vfs.TableSchema(conn, "articles")
	var articleID int
	_ = sqlitex.Execute(conn, fmt.Sprintf(`SELECT id FROM %s.articles WHERE entity_id = ? ORDER BY id LIMIT 1`, artSchema), &sqlitex.ExecOptions{
		Args: []any{entityID},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			articleID = int(stmt.ColumnInt64(0))
			return nil
		},
	})
	if articleID == 0 {
		return ArticleResult{}, fmt.Errorf("article not found")
	}

	return GetArticle(conn, articleID)
}
