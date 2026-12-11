ALTER TABLE targets
  ADD COLUMN ssh_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN ssh_port INTEGER,
  ADD COLUMN ssh_user TEXT NOT NULL DEFAULT 'root',
  ADD CONSTRAINT targets_ssh_port_check CHECK (
    (ssh_enabled = FALSE AND ssh_port IS NULL)
    OR (ssh_enabled = TRUE AND ssh_port BETWEEN 1 AND 65535 AND ssh_port <> internal_port)
  );

ALTER TABLE gameboxes
  ADD COLUMN ssh_host_port INTEGER CHECK (ssh_host_port BETWEEN 1 AND 65535),
  ADD COLUMN ssh_password_ciphertext BYTEA;

ALTER TABLE port_allocations
  ADD COLUMN kind TEXT NOT NULL DEFAULT 'service'
    CHECK (kind IN ('service','ssh'));

CREATE UNIQUE INDEX port_allocations_gamebox_kind_key
  ON port_allocations (gamebox_id, kind) WHERE gamebox_id IS NOT NULL;
