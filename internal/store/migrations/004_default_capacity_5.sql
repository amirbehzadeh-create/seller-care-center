-- Default daily capacity is 5 sellers per working day (was 20). Only days still at the old default change.
UPDATE capacity_template SET capacity = 5 WHERE working = 1 AND capacity = 20;
