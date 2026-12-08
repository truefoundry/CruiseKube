package task

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/truefoundry/cruisekube/pkg/audit"
	"github.com/truefoundry/cruisekube/pkg/contextutils"
	"github.com/truefoundry/cruisekube/pkg/logging"
	"github.com/truefoundry/cruisekube/pkg/repository/storage"
	"github.com/truefoundry/cruisekube/pkg/task/utils"
	"github.com/truefoundry/cruisekube/pkg/types"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

type ReconcileState int

const (
	StateIn          ReconcileState = iota + 1
	StateAboutToExit                // currently in, about to be out in the next run
	StateOut
)

type DisruptionForceTaskConfig struct {
	Name      string
	Enabled   bool
	Schedule  string
	ClusterID string
}

type DisruptionForceTask struct {
	kubeClient *kubernetes.Clientset
	storage    *storage.Storage
	config     *DisruptionForceTaskConfig
}

func NewDisruptionForceTask(_ context.Context, kubeClient *kubernetes.Clientset, storage *storage.Storage, taskConfig *DisruptionForceTaskConfig) *DisruptionForceTask {
	return &DisruptionForceTask{
		kubeClient: kubeClient,
		storage:    storage,
		config:     taskConfig,
	}
}

func (t *DisruptionForceTask) GetCoreTask() any {
	return t
}

func (t *DisruptionForceTask) GetName() string {
	return t.config.Name
}

func (t *DisruptionForceTask) GetSchedule() string {
	return t.config.Schedule
}

func (t *DisruptionForceTask) IsEnabled() bool {
	return t.config.Enabled
}

func (t *DisruptionForceTask) Run(ctx context.Context) error {
	ctx = contextutils.WithTask(ctx, t.config.Name)
	ctx = contextutils.WithCluster(ctx, t.config.ClusterID)

	logging.Infof(ctx, "Running disruption force task")

	now := time.Now()

	scheduleDuration, err := time.ParseDuration(t.config.Schedule)
	if err != nil {
		return fmt.Errorf("failed to parse task schedule %q: %w", t.config.Schedule, err)
	}

	workloads, err := t.storage.GetWorkloadsInCluster(t.config.ClusterID)
	if err != nil {
		logging.Errorf(ctx, "Failed to get workloads: %v", err)
		return fmt.Errorf("failed to get workloads: %w", err)
	}

	allPDBs, err := t.kubeClient.PolicyV1().PodDisruptionBudgets("").List(ctx, metav1.ListOptions{})
	if err != nil {
		logging.Errorf(ctx, "Failed to list PDBs: %v", err)
		return fmt.Errorf("failed to list PDBs: %w", err)
	}

	pdbsByNamespace := make(map[string][]policyv1.PodDisruptionBudget)
	for i := range allPDBs.Items {
		pdb := &allPDBs.Items[i]
		pdbsByNamespace[pdb.Namespace] = append(pdbsByNamespace[pdb.Namespace], *pdb)
	}

	reconciledPods := 0
	modifiedPods := 0
	reconciledPDBs := 0
	modifiedPDBs := 0
	blockingCount := 0

	for _, w := range workloads {
		stat := w.GetStat()
		if stat == nil || stat.Constraints == nil || !stat.Constraints.BlockingConsolidation {
			continue
		}
		blockingCount++

		effectiveState := t.desiredState(ctx, now, scheduleDuration, w.GetOverrides())

		t.updateDisruptionWindowMetadata(ctx, w, stat, effectiveState != StateOut)

		workloadInfo := utils.WorkloadInfo{Kind: stat.Kind, Namespace: stat.Namespace, Name: stat.Name}

		workloadObj, err := utils.GetWorkloadObject(ctx, t.kubeClient, stat.Kind, stat.Namespace, stat.Name)
		if err != nil {
			if apierrors.IsNotFound(err) {
				logging.Infof(ctx, "Workload %s/%s/%s not found, skipping: %v", stat.Kind, stat.Namespace, stat.Name, err)
			} else {
				logging.Errorf(ctx, "Failed to get workload %s/%s/%s: %v", stat.Kind, stat.Namespace, stat.Name, err)
			}
			continue
		}

		if stat.Constraints.PDB {
			podTemplate := utils.GetPodTemplateSpec(workloadObj)
			matchingPDBs := utils.FindMatchingPDBs(ctx, podTemplate.Labels, pdbsByNamespace[stat.Namespace])
			for _, pdb := range matchingPDBs {
				modified, err := t.reconcilePDB(ctx, pdb, effectiveState)
				if err != nil {
					logging.Errorf(ctx, "Failed to reconcile PDB %s/%s: %v", pdb.Namespace, pdb.Name, err)
					continue
				}
				reconciledPDBs++
				if modified {
					modifiedPDBs++
				}
			}
		}

		if stat.Constraints.DoNotDisruptAnnotation {
			selector, err := workloadObj.GetSelector()
			if err != nil {
				logging.Errorf(ctx, "Failed to get selector for workload %s/%s/%s: %v", stat.Kind, stat.Namespace, stat.Name, err)
				continue
			}

			pods, err := utils.GetPods(ctx, t.kubeClient, stat.Namespace, selector)
			if err != nil {
				logging.Errorf(ctx, "Failed to list pods for workload %s/%s/%s: %v", stat.Kind, stat.Namespace, stat.Name, err)
				continue
			}

			for i := range pods.Items {
				pod := &pods.Items[i]

				hasModifiedMarker := pod.Annotations != nil && pod.Annotations[utils.AnnotationModified] == utils.TrueValue
				if !t.hasBlockingAnnotations(pod) && !hasModifiedMarker {
					continue
				}

				modified, err := t.reconcilePod(ctx, pod, &workloadInfo, effectiveState)
				if err != nil {
					logging.Errorf(ctx, "Failed to reconcile pod %s/%s: %v", pod.Namespace, pod.Name, err)
					continue
				}
				reconciledPods++
				if modified {
					modifiedPods++
				}
			}
		}
	}

	logging.Infof(ctx, "Total workloads with blocking consolidation: %d", blockingCount)
	logging.Infof(ctx, "Disruption force task completed: reconciled: %d pods, %d PDBs, modified: %d pods, %d PDBs", reconciledPods, reconciledPDBs, modifiedPods, modifiedPDBs)
	return nil
}

// desiredState returns the reconcile state for a workload. Disruption windows are only honored
// in Cruise or disruption-only mode; any other workload resolves to StateOut, so anything relaxed
// earlier (e.g. before the mode was switched off mid-window) is restored rather than left modified.
func (t *DisruptionForceTask) desiredState(ctx context.Context, now time.Time, scheduleDuration time.Duration, overrides *types.Overrides) ReconcileState {
	if !overrides.DisruptionWindowsEnabled() || len(overrides.DisruptionWindows) == 0 {
		return StateOut
	}
	return t.computeStateFromWindows(ctx, now, scheduleDuration, overrides.DisruptionWindows)
}

func (t *DisruptionForceTask) computeStateFromWindows(ctx context.Context, now time.Time, scheduleDuration time.Duration, windows []types.DisruptionWindow) ReconcileState {
	nextRun := now.Add(scheduleDuration)

	inNow, inNext := false, false
	for _, w := range windows {
		if utils.InEvictionWindow(ctx, w.StartCron, w.EndCron, now) {
			inNow = true
		}
		if utils.InEvictionWindow(ctx, w.StartCron, w.EndCron, nextRun) {
			inNext = true
		}
	}
	if inNow {
		if inNext {
			return StateIn
		}
		return StateAboutToExit
	}
	return StateOut
}

func (t *DisruptionForceTask) hasBlockingAnnotations(pod *corev1.Pod) bool {
	if pod.Annotations == nil {
		return false
	}

	for annotationKey, expectedValue := range utils.GetDoNotDisruptAnnotations() {
		if value, exists := pod.Annotations[annotationKey]; exists && strings.EqualFold(value, expectedValue) {
			return true
		}
	}

	return false
}

func (t *DisruptionForceTask) reconcilePod(ctx context.Context, pod *corev1.Pod, workloadInfo *utils.WorkloadInfo, state ReconcileState) (bool, error) {
	if pod.Annotations == nil {
		pod.Annotations = make(map[string]string)
	}

	modified := false

	switch state {
	case StateIn:
		if pod.Annotations[utils.AnnotationModified] != utils.TrueValue {
			for key := range utils.GetDoNotDisruptAnnotations() {
				if _, exists := pod.Annotations[key]; exists {
					delete(pod.Annotations, key)
					modified = true
				}
			}
			if modified {
				pod.Annotations[utils.AnnotationModified] = utils.TrueValue
			}
		}
	case StateAboutToExit, StateOut:
		if pod.Annotations[utils.AnnotationModified] == utils.TrueValue {
			workloadSpec, err := utils.GetWorkloadPodSpec(ctx, t.kubeClient, workloadInfo)
			if err != nil {
				logging.Errorf(ctx, "Failed to get workload spec for pod %s: %v", pod.Name, err)
				return false, fmt.Errorf("failed to get workload pod spec: %w", err)
			}

			if workloadSpec != nil && workloadSpec.Annotations != nil {
				for key := range utils.GetDoNotDisruptAnnotations() {
					if val, exists := workloadSpec.Annotations[key]; exists {
						pod.Annotations[key] = val
					}
				}
			}

			delete(pod.Annotations, utils.AnnotationModified)
			modified = true
		}
	}

	if modified {
		_, err := t.kubeClient.CoreV1().Pods(pod.Namespace).Update(ctx, pod, metav1.UpdateOptions{})
		if err != nil {
			return false, fmt.Errorf("failed to update pod: %w", err)
		}
		logging.Infof(ctx, "Updated pod %s/%s", pod.Namespace, pod.Name)
		if audit.Recorder != nil {
			target := map[string]interface{}{"kind": pod.Kind, "namespace": pod.Namespace, "name": pod.Name}
			if state == StateIn {
				audit.Recorder.Record(ctx, t.config.ClusterID, types.AuditEvent{
					Type:     types.EventTypeNormal,
					Category: types.EventCategoryPODDisruptionBlockRemoved,
					Payload: types.AuditPayload{
						Message: fmt.Sprintf("DND annotations removed for disruption window for pod %s/%s", pod.Namespace, pod.Name),
						Target:  target,
						Details: map[string]interface{}{
							"workloadId": utils.GetWorkloadKey(workloadInfo.Kind, workloadInfo.Namespace, workloadInfo.Name),
							"node":       pod.Spec.NodeName,
						},
					},
				})
			} else {
				audit.Recorder.Record(ctx, t.config.ClusterID, types.AuditEvent{
					Type:     types.EventTypeNormal,
					Category: types.EventCategoryPODDisruptionBlockRestored,
					Payload: types.AuditPayload{
						Message: fmt.Sprintf("DND annotations restored after disruption window for pod %s/%s", pod.Namespace, pod.Name),
						Target:  target,
						Details: map[string]interface{}{
							"workloadId": utils.GetWorkloadKey(workloadInfo.Kind, workloadInfo.Namespace, workloadInfo.Name),
							"node":       pod.Spec.NodeName,
						},
					},
				})
			}
		}
	}

	return modified, nil
}

func (t *DisruptionForceTask) updateDisruptionWindowMetadata(ctx context.Context, w *types.WorkloadInCluster, stat *types.WorkloadStat, inDisruptionWindow bool) {
	if stat.Metadata == nil {
		stat.Metadata = &types.WorkloadStatMetadata{}
	}
	if stat.Metadata.InDisruptionWindow == inDisruptionWindow {
		return
	}
	stat.Metadata.InDisruptionWindow = inDisruptionWindow
	if err := t.storage.DB.UpsertStat(t.config.ClusterID, w.WorkloadID, *stat, w.GeneratedAt); err != nil {
		logging.Errorf(ctx, "Failed to persist InDisruptionWindow metadata for workload %s/%s/%s: %v", stat.Kind, stat.Namespace, stat.Name, err)
	} else {
		logging.Debugf(ctx, "Updated InDisruptionWindow=%v for workload %s/%s/%s", inDisruptionWindow, stat.Kind, stat.Namespace, stat.Name)
	}
}

// applyPDBReconcileState mutates pdb toward the desired disruption-window state. It returns whether the API object
// should be written with Update.
func (t *DisruptionForceTask) applyPDBReconcileState(pdb *policyv1.PodDisruptionBudget, state ReconcileState) bool {
	if pdb.Annotations == nil {
		pdb.Annotations = make(map[string]string)
	}

	modified := false

	switch state {
	case StateIn:
		if pdb.Annotations[utils.AnnotationModified] != utils.TrueValue {
			modified = true
			switch {
			case pdb.Spec.MaxUnavailable != nil:
				pdb.Annotations[utils.AnnotationPDBMaxUnavailable] = pdb.Spec.MaxUnavailable.String()
				maxUnavailable := intstr.FromString("100%")
				pdb.Spec.MaxUnavailable = &maxUnavailable
			case pdb.Spec.MinAvailable != nil:
				pdb.Annotations[utils.AnnotationPDBMinAvailable] = pdb.Spec.MinAvailable.String()
				minAvailable := intstr.FromInt32(0)
				pdb.Spec.MinAvailable = &minAvailable
			default:
				modified = false
			}

			if modified {
				pdb.Annotations[utils.AnnotationModified] = utils.TrueValue
			}
		}

	case StateAboutToExit, StateOut:
		if pdb.Annotations[utils.AnnotationModified] == utils.TrueValue {
			if val, exists := pdb.Annotations[utils.AnnotationPDBMaxUnavailable]; exists {
				maxUnavailable := intstr.Parse(val)
				pdb.Spec.MaxUnavailable = &maxUnavailable
				pdb.Spec.MinAvailable = nil
			} else if val, exists := pdb.Annotations[utils.AnnotationPDBMinAvailable]; exists {
				minAvailable := intstr.Parse(val)
				pdb.Spec.MinAvailable = &minAvailable
				pdb.Spec.MaxUnavailable = nil
			} else {
				break
			}

			delete(pdb.Annotations, utils.AnnotationPDBMaxUnavailable)
			delete(pdb.Annotations, utils.AnnotationPDBMinAvailable)
			delete(pdb.Annotations, utils.AnnotationModified)
			modified = true
		}
	}

	return modified
}

func (t *DisruptionForceTask) reconcilePDB(ctx context.Context, pdb *policyv1.PodDisruptionBudget, state ReconcileState) (bool, error) {
	ns, name := pdb.Namespace, pdb.Name
	var updated bool

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cur, err := t.kubeClient.PolicyV1().PodDisruptionBudgets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("get PDB %s/%s: %w", ns, name, err)
		}
		if !t.applyPDBReconcileState(cur, state) {
			return nil
		}
		if _, err := t.kubeClient.PolicyV1().PodDisruptionBudgets(ns).Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("update PDB %s/%s: %w", ns, name, err)
		}
		updated = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("reconcile PDB %s/%s: %w", ns, name, err)
	}

	if updated {
		logging.Infof(ctx, "Updated PDB %s/%s", ns, name)
		if audit.Recorder != nil {
			target := map[string]interface{}{"kind": "PodDisruptionBudget", "namespace": ns, "name": name}
			if state == StateIn {
				audit.Recorder.Record(ctx, t.config.ClusterID, types.AuditEvent{
					Type:     types.EventTypeNormal,
					Category: types.EventCategoryPDBRelaxed,
					Payload: types.AuditPayload{
						Message: fmt.Sprintf("PDB %s/%s relaxed for disruption window", ns, name),
						Target:  target,
						Details: map[string]interface{}{},
					},
				})
			} else {
				audit.Recorder.Record(ctx, t.config.ClusterID, types.AuditEvent{
					Type:     types.EventTypeNormal,
					Category: types.EventCategoryPDBRestored,
					Payload: types.AuditPayload{
						Message: fmt.Sprintf("PDB %s/%s restored after disruption window", ns, name),
						Target:  target,
						Details: map[string]interface{}{},
					},
				})
			}
		}
	}

	return updated, nil
}
