---
icon: lucide/sliders-horizontal
title: "Policies & modes"
description: "Recommend vs Cruise mode, eviction priority, and how per-workload policies interact with the controller and webhook."
keywords:
  - CruiseKube policies
  - Cruise mode
  - Recommend mode
  - eviction priority
---

# Policies & modes

CruiseKube separates **observation** from **enforcement** using **per-workload** settings. The **Policies & Configuration** screen is where most teams set **mode**, **eviction priority**, and related behavior (see [Dashboard](config-dashboard.md)).

---

## Optimization modes

| Mode | Behavior (intent) |
|------|-------------------|
| **Recommend** | CruiseKube **computes** recommendations and shows them in the dashboard; it does **not** apply in-place resource changes for that workload, and disruption windows are **not** honored. |
| **Cruise** | CruiseKube **applies** optimizations for that workload according to controller schedules, admission webhook behavior, and safety rules. Disruption windows are honored. |
| **Disruption-only** | CruiseKube does **not** change CPU/memory requests, but **honors disruption windows**: during a window it lifts do-not-disrupt annotations and relaxes PDBs so the node autoscaler (e.g. Karpenter) can consolidate nodes. Useful for workloads that must keep their own resource sizing (including HPA or GPU workloads) but should not block consolidation. |

Via the API, Disruption-only is `{"enabled": false, "disruption_only": true}` in the workload overrides. When `enabled` is `true`, `disruption_only` has no additional effect.

Exact labels can vary slightly by release; trust what you see in your deployed frontend.

---

## Rolling out changes safely

Typical progression:

1. **Install** and let **stats / metrics** tasks populate the database.  
2. Keep workloads on **Recommend** until recommendations look credible for your SLOs.  
3. Move cohorts to **Cruise** in stages (namespace-by-namespace or tier-by-tier).  

```mermaid
flowchart TD
  subgraph observe[Observe]
    S[Stats + metrics tasks]
    R[Dashboard — Recommend mode]
  end
  subgraph enforce[Enforce]
    A[Runtime optimizer]
    W[Admission webhook]
  end
  S --> R
  R -->|Validated| C[Cruise mode per workload]
  C --> A
  C --> W
```

**Memory-specific behavior** can still be gated at deploy time with `CRUISEKUBE_RECOMMENDATIONSETTINGS_DISABLEMEMORYAPPLICATION` (controller and webhook) if you want CPU-only automation first—see [Configuration](../reference/config.md) and [`values.yaml`](https://github.com/truefoundry/CruiseKube/blob/main/charts/cruisekube/values.yaml).

---

## Eviction Criticality/Priority (when the math does not fit)

On a crowded node, the runtime optimizer may need to **evict** lower-priority pods so the remaining set can be sized safely. Ordering is documented in depth under [Workload Criticality](../concepts/arch-algorithm.md#workload-criticality); summary:

| Level | Typical use |
|-------|-------------|
| **Low** | Default for many stateless replicas—evicted first. |
| **Medium** | Default bias for **single-replica** or **StatefulSet** workloads. |
| **High** | Evicted only when necessary after lower tiers. |
| **Very-High** | Never evicted by CruiseKube for optimization pressure. |
| **DaemonSets** | Always protected. |

Pair this with your **PDBs** and **SLOs**—CruiseKube does not replace Kubernetes disruption controls.

---

## Namespace and workload exclusions

The Helm chart supports **webhook namespace exclusions** (e.g. system namespaces). Workloads can also be **disabled** via overrides / annotations depending on version—validate in your cluster if recommendations never appear for a subset of pods.

---

## Disruption windows and operational tasks


![Add Disruption Window — visual schedule builder and UTC cron summary](/assets/screenshots/feat_disruption.png){ align=left width=400 }
Releases have introduced **disruption windows** and related controller tasks so optimization can respect **maintenance hours**. Windows only take effect for workloads in **Cruise** or **Disruption-only** mode; for any other workload, annotations and PDBs that CruiseKube relaxed are restored on the next `disruptionForce` run. If your version includes these APIs, treat them as the bridge between **aggressive savings** and **change risk**. In the dashboard you can define windows with a visual builder (timezone, days, start/end time); schedules are stored as cron expressions, with local time summarized alongside the UTC values used by the controller.


Details also live in release notes and Helm values—search `DISRUPTION` / `disruption` in [`values.yaml`](https://github.com/truefoundry/CruiseKube/blob/main/charts/cruisekube/values.yaml).

---

## Cost views vs policy

**Policies & modes** control **whether and how** resources change. **Dollar estimates** use separate **unit pricing** assumptions—see [Resource pricing](operate-resource-pricing.md).

---

## Next steps

- [Dashboard walkthrough](config-dashboard.md)  
- [Algorithm — eviction & headroom](../concepts/arch-algorithm.md)  
- [Tradeoffs](../concepts/arch-tradeoffs.md)  
- [Troubleshooting](operate-troubleshooting.md)
