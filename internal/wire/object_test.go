package wire

import (
	"strings"
	"testing"
)

// TestObjectKeepsOrderAndNumbers pins that rewriting a file changes neither the order of its
// keys nor how its numbers are spelled.
func TestObjectKeepsOrderAndNumbers(t *testing.T) {
	const text = `{"b":9007199254740993,"10":1.50,"a":{"z":null,"y":["<&>"]},"2":true}`
	v, err := Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := JSON(v); err != nil || string(got) != text {
		t.Fatalf("got %s, %v", got, err)
	}
}

// TestDecodeErrorsPointWithoutQuoting pins that a broken file is located by line and column,
// and that nothing near the break is repeated.
func TestDecodeErrorsPointWithoutQuoting(t *testing.T) {
	_, err := Decode([]byte("{\n  \"token\": secret-value\n}"))
	if err == nil || !strings.HasPrefix(err.Error(), "line 2, column 12: ") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v", err)
	}
}
