package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
)

// CardTemplateSummary 是卡片模板的列表项视图（不含展开的 cards）。
type CardTemplateSummary struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CardCount int    `json:"card_count"`
}

// ListCardTemplates 返回全部卡片模板。
func (s *Store) ListCardTemplates(ctx context.Context) ([]domain.CardTemplate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, template_ids, cards, created_at, updated_at FROM card_templates ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list card templates: %w", err)
	}
	defer rows.Close()

	var out []domain.CardTemplate
	for rows.Next() {
		t, err := scanCardTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetCardTemplate 返回单个卡片模板；不存在返回 ErrNotFound。
func (s *Store) GetCardTemplate(ctx context.Context, id int64) (domain.CardTemplate, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, name, template_ids, cards, created_at, updated_at FROM card_templates WHERE id = $1
	`, id)
	t, err := scanCardTemplate(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CardTemplate{}, ErrNotFound
	}
	if err != nil {
		return domain.CardTemplate{}, err
	}
	return t, nil
}

func scanCardTemplate(row rowScanner) (domain.CardTemplate, error) {
	var (
		t         domain.CardTemplate
		cardsJSON []byte
	)
	if err := row.Scan(&t.ID, &t.Name, &t.TemplateIDs, &cardsJSON, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return t, fmt.Errorf("storage: scan card template: %w", err)
	}
	if len(cardsJSON) > 0 {
		if err := json.Unmarshal(cardsJSON, &t.Cards); err != nil {
			return t, fmt.Errorf("storage: decode cards for card template %d: %w", t.ID, err)
		}
	}
	return t, nil
}

// CreateCardTemplate 插入卡片模板并返回 ID。
func (s *Store) CreateCardTemplate(ctx context.Context, name string, templateIDs []int64, cards []domain.CardDef) (int64, error) {
	if templateIDs == nil {
		templateIDs = []int64{}
	}
	cardsJSON, err := json.Marshal(cards)
	if err != nil {
		return 0, fmt.Errorf("storage: encode cards: %w", err)
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO card_templates (name, template_ids, cards) VALUES ($1, $2, $3) RETURNING id
	`, name, templateIDs, cardsJSON).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create card template: %w", err)
	}
	return id, nil
}

// UpdateCardTemplate 更新卡片模板名称与内容。
func (s *Store) UpdateCardTemplate(ctx context.Context, id int64, name string, templateIDs []int64, cards []domain.CardDef) error {
	if templateIDs == nil {
		templateIDs = []int64{}
	}
	cardsJSON, err := json.Marshal(cards)
	if err != nil {
		return fmt.Errorf("storage: encode cards: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE card_templates SET name = $2, template_ids = $3, cards = $4, updated_at = now() WHERE id = $1
	`, id, name, templateIDs, cardsJSON)
	if err != nil {
		return fmt.Errorf("storage: update card template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCardTemplate 删除卡片模板；仍被设备挂载时返回错误（不级联）。
func (s *Store) DeleteCardTemplate(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM card_templates c
		WHERE c.id = $1 AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.card_template_id = c.id)
	`, id)
	if err != nil {
		return fmt.Errorf("storage: delete card template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("storage: card template not found or still attached to devices")
	}
	return nil
}
