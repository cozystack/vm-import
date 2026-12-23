REGISTRY ?= ghcr.io/cozystack/vm-import
TAG ?= dev
# Further tags every image and the packages artifact are pushed under.
EXTRA_TAGS ?=
PUSH ?= 0
# Forklift publishes its images for linux/amd64 only, and LibreVDDK is built
# for it only, so nothing here runs on another architecture.
PLATFORM := linux/amd64
JOBS ?= 4

# Forklift tags its images by release channel, not by patch version.
FORKLIFT_CHANNEL := release-2.11

SOURCE_URL := https://github.com/cozystack/vm-import
CHARTS := $(sort $(dir $(wildcard packages/system/*/Chart.yaml)))
BATS_FILES := $(wildcard hack/*.bats)
CONTROLLER := packages/system/migration-controller
OPERATOR := packages/system/forklift-operator
# Each name is a stage of the operator's Dockerfile and an images/<name>.tag
# file, which its templates read.
FORKLIFT_IMAGES := forklift-operator forklift-controller forklift-api forklift-validation forklift-populator-controller forklift-ova-proxy forklift-virt-v2v

.PHONY: generate vet test helm-unit-tests bats-unit-tests unit-tests images forklift-images packages \
	image-migration-controller image-librevddk $(addprefix image-,$(FORKLIFT_IMAGES))

generate:
	hack/update-codegen.sh

vet:
	go vet ./...

test:
	GOMAXPROCS=$(JOBS) go test -p $(JOBS) ./...

helm-unit-tests:
	@set -e; for chart in $(CHARTS); do \
		if [ -d "$$chart/tests" ]; then echo "== $$chart"; helm unittest "$$chart"; fi; \
	done

bats-unit-tests:
	bats $(BATS_FILES)

unit-tests: vet test helm-unit-tests bats-unit-tests

# build-image builds image $(1) in context $(2) with extra arguments $(3).
# With PUSH=1 it leaves the pushed digest in _out/$(1).digest.
define build-image
	mkdir -p _out
	docker buildx build $(2) $(3) \
		--platform $(PLATFORM) \
		--label org.opencontainers.image.source=$(SOURCE_URL) \
		$(foreach t,$(TAG) $(EXTRA_TAGS),--tag $(REGISTRY)/$(1):$(t)) \
		--metadata-file _out/$(1).json \
		$(if $(filter 1,$(PUSH)),--push,)
	$(if $(filter 1,$(PUSH)),yq --exit-status --output-format yaml '."containerimage.digest"' _out/$(1).json > _out/$(1).digest,)
endef

# stamp writes "$(REGISTRY)/$(1):$(TAG)@<digest>" into key $(2) of the
# migration-controller values. Only a pushed image has a digest to pin.
define stamp
	$(if $(filter 1,$(PUSH)),IMAGE="$(REGISTRY)/$(1):$(TAG)@$$(cat _out/$(1).digest)" \
		yq --inplace '$(2) = strenv(IMAGE)' $(CONTROLLER)/values.yaml,)
endef

# The stamping recipes edit files in place, so the image targets must not run
# in parallel with each other.
.NOTPARALLEL:

images: image-migration-controller image-librevddk

# Not a part of `images`: upstream moves the channel tag every day, and an
# image newer than the vendored manifests asks for permissions they do not
# grant. Run it together with `make -C packages/system/forklift-operator
# update` and commit both results.
forklift-images: $(addprefix image-,$(FORKLIFT_IMAGES))

image-migration-controller:
	$(call build-image,migration-controller,.,--file $(CONTROLLER)/images/migration-controller/Dockerfile)
	$(call stamp,migration-controller,.migrationController.image)

image-librevddk:
	$(call build-image,librevddk,$(CONTROLLER)/images/librevddk)
	$(call stamp,librevddk,.vddkImage)

$(addprefix image-,$(FORKLIFT_IMAGES)): image-%:
	$(call build-image,$*,$(OPERATOR)/images/forklift,--target $* --build-arg FORKLIFT_CHANNEL=$(FORKLIFT_CHANNEL))
	$(if $(filter 1,$(PUSH)),echo "$(REGISTRY)/$*:$(TAG)@$$(cat _out/$*.digest)" > $(OPERATOR)/images/$*.tag,)

# packages publishes the charts and their PackageSources as one OCI artifact
# in the layout the Cozystack operator reads. Run it after `images`, so the
# charts carry the digests of the images just pushed. Only the build contexts
# under images/ are left out: forklift-operator reads its images/*.tag files.
packages:
	@test "$(PUSH)" = 1 || { echo "packages only publishes: run it with PUSH=1" >&2; exit 1; }
	mkdir -p _out
	set -e; for t in $(TAG) $(EXTRA_TAGS); do \
		flux push artifact oci://$(REGISTRY)/packages:$$t \
			--path=packages \
			--ignore-paths='**/images/*/,**/tests/**,**/Makefile' \
			--source=$(SOURCE_URL) \
			--revision="$$(git rev-parse --abbrev-ref HEAD)@sha1:$$(git rev-parse HEAD)" \
			2>&1 | tee _out/packages.log; \
	done
	awk -F @ '/artifact successfully pushed/ {print $$2}' _out/packages.log | tail -1 > _out/packages.digest
	test -s _out/packages.digest
