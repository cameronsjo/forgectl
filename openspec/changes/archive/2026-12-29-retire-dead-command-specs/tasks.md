## 1. Dead Code & Unspec'd Surface Removal

- [x] 1.1 Remove `forgectl branch` and `forgectl events unwatch`
- [x] 1.2 Remove unreachable dead code in `procstart`, `surface/worker`, `config`, `herdr`, `proxy`, `bench`, `clip`, and `pr`

## 2. Spec Migration & Retirement

- [x] 2.1 Migrate live `[proxy] launch_profile` and `[bench] telemetry` requirements into `launch`
- [x] 2.2 Retire orphaned `k8s`, `recipe`, `proxy`, and `bench` command specs and remove retired command docs
- [x] 2.3 Archive `retire-dead-command-specs` and validate OpenSpec strictly
