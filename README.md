# yasno-exporter

[![CI](https://github.com/frostyslav/yasno-exporter/actions/workflows/ci.yml/badge.svg)](https://github.com/frostyslav/yasno-exporter/actions/workflows/ci.yml)
[![Go version](https://img.shields.io/github/go-mod/go-version/frostyslav/yasno-exporter)](go.mod)
[![Go Report Card](https://goreportcard.com/badge/github.com/frostyslav/yasno-exporter)](https://goreportcard.com/report/github.com/frostyslav/yasno-exporter)
[![Release](https://img.shields.io/github/v/release/frostyslav/yasno-exporter)](https://github.com/frostyslav/yasno-exporter/releases)
[![Docker pulls](https://img.shields.io/docker/pulls/frostyslav/yasno-exporter)](https://hub.docker.com/r/frostyslav/yasno-exporter)
[![License: GPL-3.0](https://img.shields.io/github/license/frostyslav/yasno-exporter)](LICENSE)

Yasno (Ukraine outages) Prometheus Exporter. Reads the planned outage schedule from the Yasno API.

## Metrics
| Metric | Labels | Description |
| --- | --- | --- |
| `yasno_outage_state` | `group`, `state` | 1 for the current slot type (`Definite` = outage, `NotPlanned`, `Unknown`), 0 for the others |
| `yasno_schedule_status` | `group`, `day`, `status` | 1 for the API status of today/tomorrow (`ScheduleApplies`, `WaitingForSchedule`, `EmergencyShutdowns`) |
| `yasno_planned_outage_hour_ratio` | `group`, `day`, `hour` | Share (0 to 1) of each clock hour (Kyiv time, `00` to `23`) in a `Definite` outage; absent while the day has no schedule |
| `yasno_next_change_timestamp_seconds` | `group` | Unix time of the next state change; absent when unknown |
| `yasno_schedule_updated_timestamp_seconds` | `group` | Unix time of the last schedule update by Yasno |
| `yasno_fetch_errors_total` | | Failed fetches or evaluations |

The `group` label uses the Yasno group name as is (for example `1.1`).

## Configuration (environment)
| Variable | Default |
| --- | --- |
| `EXPORTER_PORT` | `9090` |
| `COLLECTING_INTERVAL` (seconds) | `300` |
| `LOG_LEVEL` | `INFO` |
| `YASNO_REGION_ID` / `YASNO_DSO_ID` | `25` / `902` |
| `YASNO_GROUPS` | empty = every group returned by the API. Set a comma-separated list such as `1.1,2.1` to export only those |
| `YASNO_API_URL` | built from region and DSO |

Grafana dashboard: `grafana_dashboards/yasno.json`.

## Running
```sh
docker compose up -d                                  # prebuilt image
docker compose -f docker-compose.build.yml up -d --build   # build locally
```
Metrics are served on http://localhost:9090/metrics.

## Development
```sh
make test    # tests with the race detector
make hooks   # install git hooks (needs prek and a git repo)
make lint    # run all checks (golangci-lint, actionlint, hygiene)
```
Commit messages must follow [Conventional Commits](https://www.conventionalcommits.org/).
