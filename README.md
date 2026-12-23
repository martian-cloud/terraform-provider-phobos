# Terraform Phobos Provider

Use the Phobos Provider to interact with Phobos resources.

## Requirements

- [Terraform](https://www.terraform.io/downloads.html) >= 1.0
- [Go](https://golang.org/doc/install) >= 1.26

## Building The Provider

1. Clone the repository
1. Enter the repository directory
1. Build the provider using the Go `install` command:

```shell
go install
```

## Adding Dependencies

This provider uses [Go modules](https://github.com/golang/go/wiki/Modules).
Please see the Go documentation for the most up to date information about using Go modules.

To add a new dependency `github.com/author/dependency` to your Terraform provider:

```shell
go get github.com/author/dependency
go mod tidy
```

Then commit the changes to `go.mod` and `go.sum`.

## Using the provider

To use this provider you must add the provider definition to your configuration. You can use either a static token or service account for authentication.

To use static tokens you can define your provider block as follows:

```hcl
provider "phobos" {
    host = "https://phobos.example.com"
    static_token = "my-static-token"
}
```

For a service account it would look like this:

```hcl
provider "phobos" {
    host = "https://phobos.example.com"
    service_account_id = "prn:service_account:my-org/my-service-account"
    service_account_token = "my-service-account-token"
}
```

Alternatively, you can provide these values by environment variables.

| Environment Variable           | Definition                                                      |
| ------------------------------ | --------------------------------------------------------------- |
| `PHOBOS_ENDPOINT`              | The host for Phobos.                                            |
| `PHOBOS_STATIC_TOKEN`          | The static token to use with the provider.                      |
| `PHOBOS_SERVICE_ACCOUNT_ID`    | The service account's ID (PRN or GID) to use with the provider. |
| `PHOBOS_SERVICE_ACCOUNT_TOKEN` | The service account token to use with the provider.             |

For credentials, environment variables take precedence over the values in the provider block, so a CI/CD system can supply them without changing the configuration. The host is the exception: the `host` argument takes precedence over `PHOBOS_ENDPOINT`.

In the case both static and service account credentials are passed, service account credentials take precedence.

## Developing the Provider

If you wish to work on the provider, you'll first need [Go](http://www.golang.org) installed on your machine (see [Requirements](#requirements) above).

To compile the provider, run `go install`. This will build the provider and put the provider binary in the `$GOPATH/bin` directory.

To generate or update documentation, run `go generate`.

In order to run the full suite of Acceptance tests, run `make testacc`.

_Note:_ Acceptance tests create real resources, and often cost money to run.

```shell
make testacc
```

## Security

If you've discovered a security vulnerability in the Terraform Phobos Provider, please create a new issue in this project and ask for a preferred security contact so we can setup a private means of communication (the issue should NOT include any information related to the security vulnerability).

## Statement of support

Please submit any bugs or feature requests for Phobos. Of course, MR's are even better. :)

## License

Terraform Phobos Provider is distributed under [Mozilla Public License v2.0](https://www.mozilla.org/en-US/MPL/2.0/).
