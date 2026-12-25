# Four-operator FM

Import `"std/dx"` and use `track part dx.keys {}`, `dx.bells` or `dx.bass`.
Run `cicada lib update` to pin the library. Agents can list the presets with
`cicada lib show std/dx --json`. These original patches need the keyboard
module. They use four active operators in Cicada’s six-operator engine.

| Preset | Routing | Try |
| --- | --- | --- |
| `dx.keys` | Two parallel pairs, 2 → 1 and 4 → 3 | Raise `op4_decay` to `300ms` for a longer tine attack. |
| `dx.bells` | Operator 3 also feeds 2, which modulates 1 | Lower `route3_2` to zero for a cleaner ring. |
| `dx.bass` | Operators 2 and 3 feed 1, with 4 feeding 3 | Raise `op3_feedback` to `0.4` for more bite. |

Operators 5 and 6 are silent and disconnected. All ordinary FM settings
remain available for overrides. The presets contain no factory patch data.
