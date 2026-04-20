.PHONY: help install dev test lint format clean build deploy destroy logs

PYTHON_VERSION := 3.11
LAMBDA_PLATFORM := manylinux2014_x86_64
TFVARS_FILE := slackbot.tfvars
AWS_REGION := us-west-2

help:
	@echo "KV Atlas - Makefile targets"
	@echo ""
	@echo "Development:"
	@echo "  install     Install dependencies"
	@echo "  dev         Install with dev dependencies"
	@echo "  test        Run tests"
	@echo "  lint        Run linter"
	@echo "  format      Format code"
	@echo ""
	@echo "Lambda:"
	@echo "  build       Build Lambda deployment package"
	@echo "  deploy      Deploy to AWS via Terraform"
	@echo "  destroy     Tear down AWS infrastructure"
	@echo "  logs        Tail Lambda CloudWatch logs"
	@echo ""
	@echo "Cleanup:"
	@echo "  clean       Remove build artifacts"

# Development targets
install:
	uv sync

dev:
	uv sync --extra dev

test:
	uv run pytest tests/ -v

lint:
	uv run ruff check kv_atlas/ tests/

format:
	uv run ruff check kv_atlas/ tests/ --fix
	uv run ruff format kv_atlas/ tests/

# Lambda build targets
clean:
	rm -rf dist/
	rm -rf .pytest_cache/
	rm -rf .ruff_cache/
	find . -type d -name "__pycache__" -exec rm -rf {} + 2>/dev/null || true

dist/package:
	mkdir -p dist/package

build: clean dist/package
	@echo "Installing dependencies for Lambda (Python $(PYTHON_VERSION), $(LAMBDA_PLATFORM))..."
	pip install -q \
		--platform $(LAMBDA_PLATFORM) \
		--python-version $(PYTHON_VERSION) \
		--only-binary=:all: \
		--target dist/package \
		httpx pydantic
	pip install -q \
		--platform $(LAMBDA_PLATFORM) \
		--python-version $(PYTHON_VERSION) \
		--only-binary=:all: \
		--target dist/package \
		typer rich
	@echo "Copying source code..."
	cp -r kv_atlas dist/package/
	@echo "Creating zip archive..."
	cd dist/package && zip -rq ../lambda.zip .
	@echo "Build complete: dist/lambda.zip ($$(du -h dist/lambda.zip | cut -f1))"

# Terraform targets
.PHONY: tf-init
tf-init:
	cd ../infra && terraform init

deploy: build tf-init
	@if [ ! -f "$(TFVARS_FILE)" ]; then \
		echo "Error: $(TFVARS_FILE) not found"; \
		echo "Create it with:"; \
		echo '  slack_signing_secret = "your-secret"'; \
		echo '  slack_bot_token      = "xoxb-your-token"'; \
		exit 1; \
	fi
	cd ../infra && terraform apply -var-file="../kv-atlas/$(TFVARS_FILE)" -auto-approve
	@echo ""
	@echo "Deployment complete. Slack commands URL:"
	@cd ../infra && terraform output -raw slack_commands_url
	@echo ""

destroy:
	cd ../infra && terraform destroy -var-file="../kv-atlas/$(TFVARS_FILE)" -auto-approve

logs:
	aws logs tail /aws/lambda/kv-atlas-dev --follow --region $(AWS_REGION)

# Quick deploy (skip rebuild if zip exists)
.PHONY: quick-deploy
quick-deploy: tf-init
	@if [ ! -f "dist/lambda.zip" ]; then \
		echo "No lambda.zip found, running full build..."; \
		$(MAKE) build; \
	fi
	cd ../infra && terraform apply -var-file="../kv-atlas/$(TFVARS_FILE)" -auto-approve

# Show Terraform outputs
.PHONY: outputs
outputs:
	cd ../infra && terraform output

# Invoke Lambda directly for testing
.PHONY: invoke-test
invoke-test:
	@TIMESTAMP=$$(date +%s); \
	BODY="command=/kv-atlas&text=help"; \
	SECRET=$$(grep slack_signing_secret $(TFVARS_FILE) | cut -d'"' -f2); \
	SIG_BASE="v0:$${TIMESTAMP}:$${BODY}"; \
	SIGNATURE="v0=$$(echo -n "$$SIG_BASE" | openssl dgst -sha256 -hmac "$$SECRET" | awk '{print $$2}')"; \
	aws lambda invoke \
		--function-name kv-atlas-dev \
		--region $(AWS_REGION) \
		--payload "{\"body\": \"$${BODY}\", \"headers\": {\"content-type\": \"application/x-www-form-urlencoded\", \"x-slack-request-timestamp\": \"$${TIMESTAMP}\", \"x-slack-signature\": \"$${SIGNATURE}\"}}" \
		--cli-binary-format raw-in-base64-out \
		/tmp/kv-atlas-response.json && \
	echo "Response:" && \
	cat /tmp/kv-atlas-response.json | python3 -m json.tool
