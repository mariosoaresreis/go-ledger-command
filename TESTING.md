# Ledger Command - Testing Guide

This document describes how to run unit tests and integration tests for the ledger-command application.

## Test Structure

### Unit Tests
Located in `*_test.go` files alongside the code they test:
- `internal/domain/ledger_test.go` - Domain model tests
- `internal/application/service_test.go` - Service layer tests
- `internal/handler/http_test.go` - HTTP handler tests

**Dependencies**: None (uses mocks)  
**Isolation**: Tests are isolated and can run in parallel  
**Speed**: Fast (< 5 seconds typical)

### Integration Tests
Located in separate files with build tags or naming patterns:
- `internal/adapters/postgres/repo_integration_test.go` - PostgreSQL adapter tests
- `integration_test.go` - End-to-end tests (full stack)

**Dependencies**: PostgreSQL database  
**Isolation**: Tests use separate test database  
**Speed**: Slower (30-60 seconds typical)

---

## Running Tests

### Quick Start

#### Run all tests (unit + integration):
```bash
# First, start the test database stack
make docker-up

# Then run all tests
make test
```

#### Run only unit tests (no DB required):
```bash
make test-unit
```

#### Run only integration tests (requires DB):
```bash
make test-integration
```

### Manual Commands

#### Unit tests only:
```bash
go test ./... -race -count=1 -timeout 60s -skip Integration
```

#### Integration tests only:
```bash
TEST_DATABASE_URL="postgres://ledger:ledger@localhost:5432/ledger_command_test" \
go test ./... -race -count=1 -timeout 120s -tags integration -run 'Integration|postgres_integration|integrationtest'
```

#### Specific test:
```bash
# Run a single test
go test ./internal/domain -run TestNewAccount -v

# Run tests in a package
go test ./internal/application -v

# Run with verbose output
go test ./... -v
```

#### With coverage:
```bash
# Unit tests coverage
go test ./... -race -skip Integration -coverprofile=coverage-unit.out
go tool cover -html=coverage-unit.out

# Integration tests coverage
TEST_DATABASE_URL="postgres://ledger:ledger@localhost:5432/ledger_command_test" \
go test ./... -tags integration -run 'Integration|postgres_integration' -coverprofile=coverage-integration.out
go tool cover -html=coverage-integration.out
```

---

## Setting Up for Integration Tests

### Option 1: Using Docker Compose (Recommended)

```bash
# Start the test database
make docker-up

# Verify database is ready
docker-compose ps

# Run integration tests
make test-integration

# When done
make docker-down
```

### Option 2: Manual PostgreSQL Setup

```bash
# Create test database
psql -U postgres -h localhost -c "CREATE DATABASE ledger_command_test;"

# Set environment variable (PowerShell uses $env:TEST_DATABASE_URL)
export TEST_DATABASE_URL="postgres://postgres:password@localhost:5432/ledger_command_test"

# Run integration tests
make test-integration
```

---

## CI/CD Pipeline

The GitHub Actions workflow (`.github/workflows/deploy.yml`) runs:

```yaml
- name: Test
  run: go test ./... -race -count=1 -timeout 60s
```

This runs all unit tests before deployment. Integration tests can be added with:

```yaml
- name: Integration Tests
  services:
    postgres:
      image: postgres:16-alpine
      env:
        POSTGRES_USER: ledger
        POSTGRES_PASSWORD: ledger
        POSTGRES_DB: ledger_command_test
  run: |
    TEST_DATABASE_URL="postgres://ledger:ledger@postgres:5432/ledger_command_test" \
    go test ./... -tags integration -run 'Integration|postgres_integration'
```

---

## Test Coverage Goals

| Layer | Coverage | Notes |
|-------|----------|-------|
| Domain | 95%+ | Pure business logic, fully testable |
| Application | 90%+ | Service layer, orchestration logic |
| Handler | 85%+ | HTTP parsing and response formatting |
| Adapters | 80%+ | Database/Kafka integration tests |

---

## Test Categories

### Unit Tests (Domain)
Tests the `domain` package:
- Account creation and validation
- Transaction creation and posting
- Double-entry bookkeeping rules
- Insufficient funds detection
- Balance calculations

### Unit Tests (Application)
Tests the `application` package:
- Service orchestration
- Idempotency handling
- Event publishing
- Error propagation

### Unit Tests (Handlers)
Tests the `handler` package:
- JSON request parsing
- Status code mapping
- Error response formatting
- Input validation

### Integration Tests (Adapters)
Tests real database operations:
- Account persistence
- Optimistic locking
- Transaction atomicity
- Ledger entry append-only semantics
- Concurrent transaction handling

### Integration Tests (E2E)
Full stack tests:
- Create account → Post transaction → Verify ledger
- Idempotency across retries
- Transaction reversal with balance restoration
- Insufficient funds rejection

---

## Debugging Failed Tests

### Run with verbose output:
```bash
go test ./internal/domain -run TestNewAccount -v
```

### Run with race detector:
```bash
go test -race ./...
```

### Run single test with print debugging:
```bash
go test ./internal/application -run TestCreateAccount -v
```

### Check test database state (when on docker):
```bash
docker-compose exec postgres psql -U ledger -d ledger_command_test \
  -c "SELECT * FROM accounts;"
```

---

## Performance Tips

- Tests use `count=1` to disable test caching
- `-race` flag detects data races but adds ~20% overhead
- Parallel tests run with `-parallel` flag (default is GOMAXPROCS)
- For local dev, run `make test-unit` (fast feedback)
- Run full suite before committing: `make test`

---

## Known Test Limitations

1. **No Kafka tests**: Publisher tested via mocks (real Kafka integration can be added)
2. **Single DB isolation**: Integration tests share database; cleanup between tests is critical
3. **Network latency**: Integration tests assume low network latency to DB
4. **Timezone dependent**: Tests use UTC; adjust if running in non-UTC timezone

---

## Adding New Tests

### Adding a unit test:
```go
func TestFeatureName(t *testing.T) {
    // Arrange
    svc := newMockService()
    
    // Act
    result, err := svc.SomeMethod()
    
    // Assert
    if err != nil {
        t.Errorf("got error: %v", err)
    }
}
```

### Adding an integration test:
```go
// +build integration

func TestDatabaseFeature(t *testing.T) {
    if testPool == nil {
        t.Skip("test database not available")
    }
    
    ctx := context.Background()
    truncateTables(ctx)
    
    // Test with real database
    repo := New(testPool)
    // ...
}
```

---

## Tips for Maintainable Tests

1. **Use table-driven tests** for multiple scenarios
2. **Mock external dependencies** (Kafka, external APIs)
3. **Use test helpers** (`setUp`, `tearDown`, `newMock*`)
4. **Keep tests focused** - one behavior per test
5. **Use meaningful names** - `TestCreateAccountWithNilOwnerReturnsError` is better than `TestError`
6. **Avoid test interdependence** - tests should pass in any order
7. **Clean up after tests** - truncate tables, close connections

