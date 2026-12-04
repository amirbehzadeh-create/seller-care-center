package main

import (
	"context"
	"log/slog"
	"strconv"

	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/store"
)

// demoSetup registers the local demo source (database ht_demo_source, env HT_SRC_DEMO), maps the
// "demo" source role to it (the DEMO-08/10/03 scenarios defined in code use that role) and points
// the seller-profile (contacts) lookup at it when none is configured. The demo scenarios are
// created by the definition sync that runs with every migrate (the engine is in demo mode here).
// It never touches real data and is idempotent.
func demoSetup(ctx context.Context, eng *engine.Engine, log *slog.Logger) error {
	st := eng.St
	srcs, err := st.Sources(ctx)
	if err != nil {
		return err
	}
	var srcID int64
	for _, s := range srcs {
		if s.Name == "demo" {
			srcID = s.ID
		}
	}
	if srcID == 0 {
		srcID, err = st.SaveSource(ctx, store.DataSource{Name: "demo", Kind: "mysql", DSNEnv: "HT_SRC_DEMO", TimeoutSec: 30,
			MaxRows: 5000, MinIntervalSec: 15, RecheckPerMinute: 30, Active: true, Note: "دیتای نمونه برای تست لوکال"})
		if err != nil {
			return err
		}
		log.Info("demo source created", "id", srcID)
	}
	roles, err := eng.RoleSources(ctx)
	if err != nil {
		return err
	}
	if roles[scenarios.RoleDemo] == 0 {
		if err := eng.SetRoleSource(ctx, scenarios.RoleDemo, srcID); err != nil {
			return err
		}
		log.Info("demo role mapped", "source", srcID)
	}
	// Seller profiles: the demo source also has fake marketplace_sellers/_contacts tables
	// (03_demo_contacts.sql), so the suggested contact query runs unchanged.
	if set, err := st.Settings(ctx); err != nil {
		return err
	} else if set[engine.SettingContactSource] == "" {
		if err := st.SetSetting(ctx, engine.SettingContactSource, strconv.FormatInt(srcID, 10)); err != nil {
			return err
		}
		if err := st.SetSetting(ctx, engine.SettingContactSQL, engine.DefaultContactSQL); err != nil {
			return err
		}
		log.Info("demo contact source configured", "source", srcID)
	}
	log.Info("demo ready: start the server with HT_DEMO=true to see the demo scenarios")
	return nil
}
