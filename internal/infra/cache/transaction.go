package cache

import (
	"context"

	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres"
)

type transactionManager interface {
	Do(context.Context, func(context.Context) error) error
}
type Transactions struct {
	next  transactionManager
	cache *Cache
}

func WrapTransactions(next transactionManager, c *Cache) *Transactions {
	return &Transactions{next: next, cache: c}
}

func (t *Transactions) Do(ctx context.Context, fn func(context.Context) error) error {
	_, nested := postgres.TxFromContext(ctx)

	err := t.next.Do(ctx, fn)
	if err == nil && !nested {
		t.cache.Clear(ctx)
	}

	return err
}
