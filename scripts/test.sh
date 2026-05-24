#!/bin/bash
# Script to run tests separately for the ledger-command application

set -e

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

show_help() {
    cat << EOF
Usage: ./scripts/test.sh [COMMAND] [OPTIONS]

COMMANDS:
    unit                    Run unit tests only (no database required)
    integration             Run integration tests (requires PostgreSQL)
    coverage                Generate coverage report for unit tests
    coverage-integration    Generate coverage report for integration tests
    all                     Run all tests (unit + integration)
    help                    Show this help message

OPTIONS:
    -v, --verbose           Verbose output
    -r, --race              Enable race detector (included by default)

EXAMPLES:
    ./scripts/test.sh unit
    ./scripts/test.sh integration
    ./scripts/test.sh coverage
    ./scripts/test.sh all -v

EOF
}

run_unit_tests() {
    echo -e "${BLUE}🧪 Running Unit Tests...${NC}"
    go test ./... -race -count=1 -timeout 60s -skip Integration
    echo -e "${GREEN}✓ Unit tests passed${NC}\n"
}

run_integration_tests() {
    echo -e "${BLUE}🧪 Running Integration Tests...${NC}"

    # Check if database is available
    if ! command -v docker-compose &> /dev/null; then
        echo -e "${YELLOW}ℹ  Docker Compose not found. Trying to connect to PostgreSQL...${NC}"
    fi

    TEST_DATABASE_URL="${TEST_DATABASE_URL:-postgres://ledger:ledger@localhost:5432/ledger_command_test}" \
    go test ./... -race -count=1 -timeout 120s -tags integration -run 'TestMain|Integration|postgres_integration|integrationtest|TestE2E' || {
        echo -e "${YELLOW}⚠ Integration tests need PostgreSQL. Set up with: make docker-up${NC}"
        exit 1
    }
    echo -e "${GREEN}✓ Integration tests passed${NC}\n"
}

run_all_tests() {
    run_unit_tests
    run_integration_tests
    echo -e "${GREEN}✓ All tests passed${NC}\n"
}

generate_coverage() {
    echo -e "${BLUE}📊 Generating Unit Test Coverage...${NC}"
    go test ./... -race -skip Integration -coverprofile=coverage-unit.out
    go tool cover -html=coverage-unit.out -o coverage-unit.html
    echo -e "${GREEN}✓ Coverage report: coverage-unit.html${NC}\n"
}

generate_integration_coverage() {
    echo -e "${BLUE}📊 Generating Integration Test Coverage...${NC}"
    TEST_DATABASE_URL="${TEST_DATABASE_URL:-postgres://ledger:ledger@localhost:5432/ledger_command_test}" \
    go test ./... -tags integration -run 'Integration|postgres_integration' -coverprofile=coverage-integration.out
    go tool cover -html=coverage-integration.out -o coverage-integration.html
    echo -e "${GREEN}✓ Coverage report: coverage-integration.html${NC}\n"
}

# Parse command
COMMAND="${1:-help}"
VERBOSE="${2:-}"

case "$COMMAND" in
    unit)
        run_unit_tests
        ;;
    integration)
        run_integration_tests
        ;;
    all)
        run_all_tests
        ;;
    coverage)
        generate_coverage
        ;;
    coverage-integration)
        generate_integration_coverage
        ;;
    help)
        show_help
        ;;
    *)
        echo "Unknown command: $COMMAND"
        show_help
        exit 1
        ;;
esac

