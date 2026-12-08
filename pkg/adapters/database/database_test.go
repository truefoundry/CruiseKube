package database

import (
	"os"
	"testing"
	"time"

	"github.com/truefoundry/cruisekube/pkg/ports"
	"github.com/truefoundry/cruisekube/pkg/types"
)

func TestSQLiteStorage(t *testing.T) {
	// Create a temporary database file
	dbPath := "./test_cruisekube.db"
	defer os.Remove(dbPath)

	config := DatabaseConfig{
		Type:     "sqlite",
		Database: dbPath,
	}

	storage, err := NewDatabase(config)
	if err != nil {
		t.Fatalf("Failed to create SQLite storage: %v", err)
	}
	defer storage.Close()

	testStorage(t, storage)
}

func testStorage(t *testing.T, storage ports.Database) {
	clusterID := "test-cluster"
	workloadID := "test-workload"

	// Test UpsertStat
	stat := types.WorkloadStat{
		WorkloadIdentifier:         workloadID,
		Kind:                       "Deployment",
		Namespace:                  "default",
		Name:                       "test-app",
		CreationTime:               time.Now(),
		UpdatedAt:                  time.Now(),
		Replicas:                   1,
		EvictionRanking:            types.EvictionRankingMedium,
		ContainerStats:             []types.ContainerStats{},
		OriginalContainerResources: []types.OriginalContainerResources{},
	}

	err := storage.UpsertStat(clusterID, workloadID, stat, time.Now())
	if err != nil {
		t.Fatalf("Failed to upsert stat: %v", err)
	}

	// Test HasWorkloadForCluster
	exists, err := storage.HasWorkloadForCluster(clusterID, workloadID)
	if err != nil {
		t.Fatalf("Failed to check if stat exists: %v", err)
	}
	if !exists {
		t.Error("Expected stat to exist after upsert")
	}

	// Test GetStatCountForCluster
	count, err := storage.GetStatCountForCluster(clusterID)
	if err != nil {
		t.Fatalf("Failed to get stat count: %v", err)
	}
	if count != 1 {
		t.Errorf("Expected count to be 1, got %d", count)
	}

	// Test GetStatForWorkload
	retrievedStat, err := storage.GetStatForWorkload(clusterID, workloadID)
	if err != nil {
		t.Fatalf("Failed to get stat: %v", err)
	}
	if retrievedStat.WorkloadIdentifier != workloadID {
		t.Errorf("Expected workload ID %s, got %s", workloadID, retrievedStat.WorkloadIdentifier)
	}
	if retrievedStat.Kind != "Deployment" {
		t.Errorf("Expected kind Deployment, got %s", retrievedStat.Kind)
	}

	// Test DeleteWorkload
	err = storage.DeleteWorkload(clusterID, workloadID)
	if err != nil {
		t.Fatalf("Failed to delete stat: %v", err)
	}

	// Verify deletion
	exists, err = storage.HasWorkloadForCluster(clusterID, workloadID)
	if err != nil {
		t.Fatalf("Failed to check if stat exists after deletion: %v", err)
	}
	if exists {
		t.Error("Expected stat to not exist after deletion")
	}

	rows := []types.PodResourceRecommendationRow{
		{WorkloadID: "Deployment/default/test-app/nginx", NodeName: "node-1", Namespace: "default", Pod: "test-app-abc", Container: "nginx", Recommendation: `{"cpu_request":0.5,"memory_request":512,"cpu_limit":1,"memory_limit":1000,"to_be_evicted":false}`, Current: `{"cpu_request":0.75,"memory_request":768}`},
		{WorkloadID: "Deployment/default/test-app/sidecar", NodeName: "node-1", Namespace: "default", Pod: "test-app-abc", Container: "sidecar", Recommendation: "", Current: `{"cpu_request":0.1,"memory_request":128}`},
	}
	err = storage.SavePodRecommendations(clusterID, rows)
	if err != nil {
		t.Fatalf("Failed to save pod recommendations: %v", err)
	}
	clusterRows, err := storage.GetPodRecommendationsForCluster(clusterID)
	if err != nil {
		t.Fatalf("Failed to get pod recommendations for cluster: %v", err)
	}
	if len(clusterRows) != len(rows) {
		t.Fatalf("Expected %d pod recommendation rows, got %d", len(rows), len(clusterRows))
	}
	for i := range rows {
		if clusterRows[i].Current != rows[i].Current {
			t.Fatalf("Expected current payload %q, got %q", rows[i].Current, clusterRows[i].Current)
		}
	}
	workloadRows, err := storage.GetPodRecommendationsForWorkload(clusterID, rows[0].WorkloadID)
	if err != nil {
		t.Fatalf("Failed to get pod recommendations for workload: %v", err)
	}
	if len(workloadRows) != 1 {
		t.Fatalf("Expected 1 workload row, got %d", len(workloadRows))
	}
	if workloadRows[0].Current != rows[0].Current {
		t.Fatalf("Expected workload current payload %q, got %q", rows[0].Current, workloadRows[0].Current)
	}
	err = storage.SavePodRecommendations(clusterID, nil)
	if err == nil {
		t.Error("SavePodRecommendations with nil rows should return error")
	}
}

func TestBatchUpdateOverridesMergesExistingFields(t *testing.T) {
	dbPath := t.TempDir() + "/batch_overrides.db"
	db, err := NewDatabase(DatabaseConfig{Type: "sqlite", Database: dbPath})
	if err != nil {
		t.Fatalf("Failed to create SQLite storage: %v", err)
	}
	defer db.Close()

	clusterID := "test-cluster"
	workloadID := "Deployment:default:api"
	if err := db.UpsertStat(clusterID, workloadID, types.WorkloadStat{
		WorkloadIdentifier: workloadID,
		Kind:               "Deployment",
		Namespace:          "default",
		Name:               "api",
		CreationTime:       time.Now(),
		UpdatedAt:          time.Now(),
	}, time.Now()); err != nil {
		t.Fatalf("Failed to upsert stat: %v", err)
	}

	ranking := types.EvictionRankingHigh
	disruptionOnly := true
	windows := []types.DisruptionWindow{{StartCron: "0 1 * * *", EndCron: "0 3 * * *"}}
	if err := db.UpdateStatOverridesForWorkload(clusterID, workloadID, &types.Overrides{
		EvictionRanking:   &ranking,
		DisruptionOnly:    &disruptionOnly,
		DisruptionWindows: windows,
	}); err != nil {
		t.Fatalf("Failed to set overrides: %v", err)
	}

	enabled := true
	updated, err := db.BatchUpdateStatOverridesForWorkloads(clusterID, []string{workloadID, "Deployment:default:missing"}, &types.Overrides{Enabled: &enabled})
	if err != nil {
		t.Fatalf("Batch update failed: %v", err)
	}
	if len(updated) != 1 || updated[0] != workloadID {
		t.Fatalf("Expected only %s to be updated, got %v", workloadID, updated)
	}

	got, err := db.GetStatOverridesForWorkload(clusterID, workloadID)
	if err != nil {
		t.Fatalf("Failed to read overrides: %v", err)
	}
	if got.Enabled == nil || !*got.Enabled {
		t.Errorf("Expected Enabled=true after batch update")
	}
	if got.DisruptionOnly == nil || !*got.DisruptionOnly {
		t.Errorf("Expected DisruptionOnly to be preserved")
	}
	if got.EvictionRanking == nil || *got.EvictionRanking != types.EvictionRankingHigh {
		t.Errorf("Expected EvictionRanking to be preserved")
	}
	if len(got.DisruptionWindows) != 1 || got.DisruptionWindows[0] != windows[0] {
		t.Errorf("Expected DisruptionWindows to be preserved, got %v", got.DisruptionWindows)
	}
}
