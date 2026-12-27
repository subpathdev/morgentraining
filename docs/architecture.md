# Architecture

```mermaid
flowchart LR
    page["Training page"] -->|REST| httpapi["internal/httpapi"]
    admin["Verwalten page, agents"] -->|MCP| mcpapi["internal/mcpapi"]
    files["Plan and people YAML"] --> importer["internal/importer"]
    httpapi --> training["internal/training<br/>people, plans, rounds, streaks"]
    mcpapi --> training
    importer --> training
    training -->|Repository| sqlite["internal/sqlite"] --> db[("SQLite file")]
```

## Data model

```mermaid
classDiagram
    direction LR
    Plan "1" *-- "1..*" PlanVersion
    PlanVersion "1" *-- "1..*" Block
    Block "1" *-- "1..*" Step
    Step "0..*" --> "1" Exercise
    Person "1" --> "0..*" Assignment
    Assignment "0..*" --> "1" Plan
    Person "1" --> "0..*" Round
    Round "0..*" --> "1" PlanVersion
```

Saved plan versions never change, and every round points to the version it used, so history stays exact. The layering rules are described under **Code layout** in the [README](https://github.com/subpathdev/morgentraining/blob/main/README.md).
