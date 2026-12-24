# VM import for Cozystack

Moves virtual machines from VMware vSphere into a Cozystack tenant. A tenant registers a vCenter as a `VMImportSource`, names the machines in a `VMImportTask`, and gets ordinary `VMInstance` and `VMDisk` objects.

The project is packaged on its own and installs on top of Cozystack as external packages. [Konveyor Forklift](https://github.com/kubev2v/forklift) copies the disks.

| Package | What it installs |
|---|---|
| `cozystack.forklift-operator` | the Forklift operator |
| `cozystack.forklift` | the Forklift instance, limited to what a vSphere import needs |
| `cozystack.migration-controller` | the `forklift.cozystack.io` API and its controller |

## Installation

The cluster needs the KubeVirt, CDI and cert-manager packages of Cozystack. Everything here runs on linux/amd64 nodes.

```bash
kubectl apply -f https://raw.githubusercontent.com/cozystack/vm-import/main/init.yaml
```

[`init.yaml`](init.yaml) registers the packages artifact and installs the three packages. On a Cozystack release that still carries VM import in its own tree, first remove these packages from `bundles.enabledPackages`: both define the same `PackageSource` names.

## Usage

The API, the vCenter privileges, storage requirements and known failures are described in the [controller's README](packages/system/migration-controller/README.md).

## Development

```bash
make generate     # deepcopy functions and CRDs
make unit-tests   # Go, Helm and Bats tests
make images       # build the images; PUSH=1 publishes them and pins the digests
make packages PUSH=1
```

## License

Apache 2.0, see [LICENSE](LICENSE).
