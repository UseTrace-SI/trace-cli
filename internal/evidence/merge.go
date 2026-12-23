package evidence

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

// Merge takes in the log of an imported history. What that computer said
// becomes this one's own, like all other history that is imported; statements
// of others keep their signature and are checked like any that arrive.
func Merge(ctx context.Context, tx Execer, r Reader, from Querier) (Received, error) {
	rows, err := from.QueryContext(ctx, "SELECT signer,id,after,at,body,source FROM evidence ORDER BY rowid")
	if err != nil {
		return Received{}, fmt.Errorf("reading imported evidence: %w", err)
	}
	defer rows.Close()
	var own Received
	bySource := map[string][][]byte{}
	for rows.Next() {
		var signer, id, after, body, source string
		var at int64
		if err := rows.Scan(&signer, &id, &after, &at, &body, &source); err != nil {
			return own, fmt.Errorf("reading imported evidence: %w", err)
		}
		if signer != "" {
			bySource[source] = append(bySource[source], []byte(body))
			continue
		}
		s, err := unsigned(id, after, at, body)
		var problem Problem
		if errors.As(err, &problem) {
			own.refuse(problem.Error())
			continue
		}
		if err != nil {
			return own, err
		}
		var known bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM evidence WHERE signer='' AND id=?)", id).Scan(&known); err != nil {
			return own, fmt.Errorf("reading evidence: %w", err)
		}
		if known {
			own.Known++
			continue
		}
		if err := insert(ctx, tx, s, "", 0); err != nil {
			return own, err
		}
		own.Added++
	}
	if err := rows.Err(); err != nil {
		return own, fmt.Errorf("reading imported evidence: %w", err)
	}
	for source, lines := range bySource {
		got, err := Receive(ctx, tx, r, source, lines, Rules{})
		if err != nil {
			return own, err
		}
		own.Added, own.Known, own.Withdrawn = own.Added+got.Added, own.Known+got.Known, own.Withdrawn+got.Withdrawn
		for reason, n := range got.Refused {
			for range n {
				own.refuse(reason)
			}
		}
	}
	return own, nil
}

// unsigned reads a row of the computer whose history this is. An import can
// come from anyone, so secrets are masked again.
func unsigned(id, after string, at int64, body string) (Signed, error) {
	clean, err := (redact.Redactor{}).JSON([]byte(body))
	if err != nil {
		return Signed{}, ErrDamaged
	}
	s, err := decode(clean)
	if err != nil {
		return Signed{}, err
	}
	s.ID, s.At = id, at
	if s.Finding != nil {
		s.Finding.After = strings.Fields(after)
	}
	check := s
	check.Audience = ForRepository
	if err := check.validate(); err != nil {
		return Signed{}, err
	}
	return Signed{Statement: s, Line: clean}, nil
}
