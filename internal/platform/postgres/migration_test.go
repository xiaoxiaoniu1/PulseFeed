package postgres

import "testing"

func TestMigrationURL(t *testing.T) {
	for _, scheme := range []string{"postgres", "postgresql", "pgx5"} {
		const address = "://db:5432/test?sslmode=disable&application_name=postgres://"
		if got := migrationURL(scheme + address); got != "pgx5"+address {
			t.Errorf("unexpected migration URL %s", got)
		}
	}
}
