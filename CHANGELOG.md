# Changelog

## [2.1.0](https://github.com/uubk/vyos-gnmi/compare/v2.0.1...v2.1.0) (2026-12-24)


### Features

* **state:** serve the peers of WireGuard interfaces ([66f0d0b](https://github.com/uubk/vyos-gnmi/commit/66f0d0bc29ffa1839ee08988e91b592942a9ee35))
* **state:** serve the peers of WireGuard interfaces ([7c46f6b](https://github.com/uubk/vyos-gnmi/commit/7c46f6b45189ce8a86aa00ba8dc0c04235b30750))


### Bug Fixes

* **schema:** keep WireGuard's preshared-key secret ([be3661d](https://github.com/uubk/vyos-gnmi/commit/be3661d9e319ae64056868605e91cf7034890365))

## [2.0.1](https://github.com/uubk/vyos-gnmi/compare/v2.0.0...v2.0.1) (2026-12-18)


### Bug Fixes

* use the /v2 module path ([7fc2eba](https://github.com/uubk/vyos-gnmi/commit/7fc2eba1fd25d4c90cd959fe60e58a98e2692935))
* use the /v2 module path ([02d30d9](https://github.com/uubk/vyos-gnmi/commit/02d30d9021045fa060ea42ab8c17e7397772d5ce))

## [2.0.0](https://github.com/uubk/vyos-gnmi/compare/v1.1.0...v2.0.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* always serve gateway gRPC over TLS

### Features

* Allow HTTPs config changes through the API ([7b166df](https://github.com/uubk/vyos-gnmi/commit/7b166df4ce2bcd9fdeffc3216ed453bf472750ce))
* always serve gateway gRPC over TLS ([35e9798](https://github.com/uubk/vyos-gnmi/commit/35e9798dabfca3d979c4809d1694b6f365c5e666))
* Apply changes of service https through the gateway ([6ef3870](https://github.com/uubk/vyos-gnmi/commit/6ef3870e528f04663c3e6c4a0a41d1f34ae77370))
* bootstrap gateway targets with gNMI ([9ea3955](https://github.com/uubk/vyos-gnmi/commit/9ea395586e5e1e56f8c00b6acf8b496e98f56bdc))
* Change the gateway's API key along with the router's ([ae6b266](https://github.com/uubk/vyos-gnmi/commit/ae6b266de2aec5ec469667132ffa4f5de288d3a6))
* let a Set of the gateway remove its last router ([987195a](https://github.com/uubk/vyos-gnmi/commit/987195a36de3bf2e7895e27b37c78011591dda5c))
* Support runs with no target ([9638c1a](https://github.com/uubk/vyos-gnmi/commit/9638c1a70d12b49c418774cfa4d5579e02ae3bc8))

## [1.1.0](https://github.com/uubk/vyos-gnmi/compare/v1.0.0...v1.1.0) (2026-12-12)


### ⚠ BREAKING CHANGES

* state.Querier has the new method QueryGroup.

### Features

* Add vyostest package to run a fake gateway ([cb19c63](https://github.com/uubk/vyos-gnmi/commit/cb19c6343fc639b3848e9a4fa2652a3b2132f81e))
* Mask secrets ([b8ac560](https://github.com/uubk/vyos-gnmi/commit/b8ac5604c7bbe51823234ddc662088e797d31df5))
* Mask secrets ([fc844ed](https://github.com/uubk/vyos-gnmi/commit/fc844ed355daed852a7710879cb72e7067c0c0c5))
* Serve kernel interface details ([83ff83e](https://github.com/uubk/vyos-gnmi/commit/83ff83e4cdaa4c454cd682933034d5b83f538b40))
* Serve system uptime in seconds ([3fe00c1](https://github.com/uubk/vyos-gnmi/commit/3fe00c106132e1a00f32dbf21cf00b384a3ac19e))


### Bug Fixes

* Accept gRPC keepalive pings every 30 s ([52930ec](https://github.com/uubk/vyos-gnmi/commit/52930ec3a5a3207a265d400c23e3c1d6e1b82720))
* **deps:** update gnxi-kit to v1.1.0 ([def4089](https://github.com/uubk/vyos-gnmi/commit/def40897f8018b21f05d51b1b3f7cf6527e9bc5d))
* **deps:** update gnxi-kit to v1.1.0 ([ef7613b](https://github.com/uubk/vyos-gnmi/commit/ef7613b0ef89951ed748ff3af796acdad5281c67))
* Serve PROTO Get and Subscribe on named routers ([52b48be](https://github.com/uubk/vyos-gnmi/commit/52b48be3197ba46c7bb9142ec8f340f11d9f3e0d))


### Miscellaneous Chores

* release 1.1.0 ([00cc665](https://github.com/uubk/vyos-gnmi/commit/00cc6659195fa636cf8ee384dd72299f4b8561bd))

## 1.0.0 (2026-12-08)


### Features

* Initial import ([21482ee](https://github.com/uubk/vyos-gnmi/commit/21482eea0b5f6d88dae8537d72bfacbf859dd79d))
