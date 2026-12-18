package store_test

import (
	"testing"

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

func TestMemoryContract(t *testing.T) {
	storetest.Contract(t, func(o store.Options) store.Store { return store.NewMemory(o) })
}

func TestMemorySentContract(t *testing.T) {
	storetest.SentContract(t, func(o store.Options) store.SentStore { return store.NewMemory(o) })
}
