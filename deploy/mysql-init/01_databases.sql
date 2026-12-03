-- Without this the client charset (latin1 in the container and in a default client) double-encodes Persian text.
SET NAMES utf8mb4;
-- Runs once when the local MySQL container is created (docker-entrypoint-initdb.d).
-- LOCAL DEVELOPMENT ONLY. On the company server, create databases/users with your own passwords.

-- Demo "source" database with fake sellers, read through a read-only user (like the real sources will be).
CREATE DATABASE IF NOT EXISTS ht_demo_source CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'ht_demo_ro'@'%' IDENTIFIED BY 'demo_ro_local';
GRANT SELECT ON ht_demo_source.* TO 'ht_demo_ro'@'%';

-- Database for the integration test (all its tables are dropped by the test).
CREATE DATABASE IF NOT EXISTS ht_test CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
GRANT ALL PRIVILEGES ON ht_test.* TO 'ht'@'%';
FLUSH PRIVILEGES;
