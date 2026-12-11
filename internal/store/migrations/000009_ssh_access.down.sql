DROP INDEX IF EXISTS port_allocations_gamebox_kind_key;
DELETE FROM port_allocations WHERE kind='ssh';
ALTER TABLE port_allocations DROP COLUMN kind;
ALTER TABLE gameboxes DROP COLUMN ssh_password_ciphertext, DROP COLUMN ssh_host_port;
ALTER TABLE targets DROP CONSTRAINT targets_ssh_port_check;
ALTER TABLE targets DROP COLUMN ssh_user, DROP COLUMN ssh_port, DROP COLUMN ssh_enabled;
