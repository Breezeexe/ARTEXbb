package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type ProgramChatSummary struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Title     string `json:"title"`
	Revision  int64  `json:"revision"`
}

type ProgramChatTurn struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
	Remember  bool   `json:"remember"`
}

type ProgramChat struct {
	ProgramChatSummary
	Turns []ProgramChatTurn `json:"turns"`
}

// ChatStore is bound to the program named by the route, never to the
// operator's current sidebar selection or a legacy agent conversation.
type ChatStore struct {
	ctx       context.Context
	query     policyQueryer
	companyID int64
}

func (d *DB) WithChatOperator(ctx context.Context, userID int64, sessionID string, companyID int64, op func(*ChatStore) error) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		if companyID <= 0 {
			return ErrPolicyInvalid
		}
		if err := s.LockCompany(companyID); err != nil {
			return err
		}
		return op(&ChatStore{ctx: ctx, query: s.query, companyID: companyID})
	})
}

func (s *ChatStore) List() ([]ProgramChatSummary, error) {
	rows, err := s.query.QueryContext(s.ctx, `
SELECT id, company_id, title, revision FROM public.program_chats
WHERE company_id = $1 ORDER BY updated_at DESC, id DESC`, s.companyID)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	list := []ProgramChatSummary{}
	for rows.Next() {
		var c ProgramChatSummary
		if err := rows.Scan(&c.ID, &c.CompanyID, &c.Title, &c.Revision); err != nil {
			return nil, errPolicyStorage
		}
		list = append(list, c)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	return list, nil
}

func (s *ChatStore) Get(id int64) (*ProgramChat, error) {
	rows, err := s.query.QueryContext(s.ctx, `
SELECT c.id, c.company_id, c.title, c.revision, t.user_text, t.assistant_text, t.remember
FROM public.program_chats c JOIN public.program_chat_turns t ON t.chat_id = c.id
WHERE c.company_id = $1 AND c.id = $2 ORDER BY t.revision`, s.companyID, id)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	var c ProgramChat
	for rows.Next() {
		var turn ProgramChatTurn
		if err := rows.Scan(&c.ID, &c.CompanyID, &c.Title, &c.Revision, &turn.User, &turn.Assistant, &turn.Remember); err != nil {
			return nil, errPolicyStorage
		}
		c.Turns = append(c.Turns, turn)
	}
	if rows.Err() != nil || int64(len(c.Turns)) != c.Revision {
		return nil, errPolicyStorage
	}
	if c.ID == 0 {
		return nil, ErrPolicyNotFound
	}
	return &c, nil
}

// Memory only includes messages the operator marked. Do not copy model
// replies or duplicate the current conversation's recent turns. Bound prompt
// size in UTF-8 bytes, not by dropping short notes after a fixed count.
func (s *ChatStore) Memory(currentID, firstHistoryRevision int64) ([]string, error) {
	rows, err := s.query.QueryContext(s.ctx, `
SELECT t.user_text
FROM public.program_chats c JOIN public.program_chat_turns t ON t.chat_id = c.id
WHERE c.company_id = $1 AND t.remember AND (c.id <> $2 OR t.revision < $3)
ORDER BY t.saved_at DESC, t.chat_id DESC, t.revision DESC`, s.companyID, currentID, firstHistoryRevision)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	var memory []string
	remaining := 128 << 10
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, errPolicyStorage
		}
		if len(text) > remaining {
			break
		}
		memory = append(memory, text)
		remaining -= len(text)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	return memory, nil
}

// Append compares the head again after inference: concurrent tabs can never
// append a reply based on a superseded history.
func (s *ChatStore) Append(id, expected int64, turn ProgramChatTurn) (*ProgramChat, error) {
	if id == 0 {
		first, _, _ := strings.Cut(strings.TrimSpace(turn.User), "\n")
		title := []rune(strings.TrimSpace(first))
		if err := s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_chats (company_id, title) VALUES ($1, $2) RETURNING id`,
			s.companyID, string(title[:min(80, len(title))])).Scan(&id); err != nil {
			return nil, errPolicyStorage
		}
	} else {
		err := s.query.QueryRowContext(s.ctx, `
UPDATE public.program_chats SET revision = revision + 1, updated_at = pg_catalog.clock_timestamp()
WHERE company_id = $1 AND id = $2 AND revision = $3 RETURNING id`, s.companyID, id, expected).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPolicyConflict
		}
		if err != nil {
			return nil, errPolicyStorage
		}
	}
	if err := s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_chat_turns (chat_id, revision, user_text, assistant_text, remember)
VALUES ($1, $2, $3, $4, $5) RETURNING chat_id`, id, expected+1, turn.User, turn.Assistant, turn.Remember).Scan(&id); err != nil {
		return nil, errPolicyStorage
	}
	return s.Get(id)
}
