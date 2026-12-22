-- A successful no-op consumes its update draft without emitting a release event.
-- Keep the retry receipt on the tombstone, including its original base revision.
ALTER TABLE public.routing_bundles ADD COLUMN unchanged_operation_id uuid;
CREATE UNIQUE INDEX routing_unchanged_operation_idx ON public.routing_bundles(unchanged_operation_id)
    WHERE unchanged_operation_id IS NOT NULL;
