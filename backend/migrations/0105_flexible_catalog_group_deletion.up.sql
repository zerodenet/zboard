-- Applied by reconcileFlexibleCatalogGroupDeletionSchema. Plans and historical
-- subscriptions may survive node group deletion and catalog cleanup without
-- restrictive foreign-key deadlocks.
SELECT 1;
