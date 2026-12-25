-- Migration: 000009_ssp_notice_outbox.down.sql
-- Rollback durable win/loss notice delivery.
DROP TABLE IF EXISTS ssp_notice_outbox;
