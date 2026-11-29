CREATE TABLE IF NOT EXISTS `users` (
  `id` varchar(191) NOT NULL,
  `email` text NOT NULL,
  `name` varchar(191) DEFAULT NULL,
  `avatar_url` text DEFAULT NULL,
  `avatar_version` varchar(191) DEFAULT NULL,
  `login` varchar(191) DEFAULT NULL,
  `password_hash` longblob DEFAULT NULL,
  `admin` tinyint(1) DEFAULT NULL,
  `disabled` tinyint(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_users_login` (`login`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `projects` (
  `id` varchar(191) NOT NULL,
  `owner_id` varchar(191) NOT NULL,
  `name` varchar(191) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_projects_owner_name` (`owner_id`,`name`),
  UNIQUE KEY `idx_projects_owner_id` (`owner_id`,`id`),
  CONSTRAINT `projects_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `agent_sessions` (
  `id` varchar(191) NOT NULL,
  `owner_id` varchar(191) NOT NULL,
  `project_id` varchar(191) NOT NULL DEFAULT '',
  `title` varchar(191) NOT NULL,
  `turn_count` bigint(20) NOT NULL,
  `created_at` datetime(6) NOT NULL,
  `updated_at` datetime(6) NOT NULL,
  `pinned` tinyint(1) NOT NULL DEFAULT 0,
  `custom_title` tinyint(1) NOT NULL DEFAULT 0,
  `read_through` bigint(20) NOT NULL DEFAULT 0,
  `archived_at` datetime(6) DEFAULT NULL,
  `project_ref` varchar(191) GENERATED ALWAYS AS (nullif(`project_id`,'')) STORED,
  PRIMARY KEY (`id`),
  UNIQUE KEY `idx_sessions_owner_id` (`owner_id`,`id`),
  KEY `idx_sessions_recent` (`owner_id`,`pinned` DESC,`updated_at` DESC,`id` DESC),
  KEY `owner_id` (`owner_id`,`project_ref`),
  KEY `idx_sessions_project_recent` (`owner_id`,`project_id`,`pinned` DESC,`updated_at` DESC,`id` DESC),
  CONSTRAINT `agent_sessions_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE,
  CONSTRAINT `agent_sessions_ibfk_2` FOREIGN KEY (`owner_id`, `project_ref`) REFERENCES `projects` (`owner_id`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `runs` (
  `id` varchar(191) NOT NULL,
  `owner_id` varchar(191) DEFAULT NULL,
  `session_id` varchar(191) DEFAULT NULL,
  `retry_of` varchar(191) DEFAULT NULL,
  `sequence` bigint(20) DEFAULT NULL,
  `policy` varchar(191) DEFAULT NULL,
  `backend` varchar(191) DEFAULT NULL,
  `prompt` longtext NOT NULL,
  `payload` longtext DEFAULT NULL,
  `steering` longtext DEFAULT NULL,
  `parts` longtext DEFAULT NULL,
  `agent_messages` longblob DEFAULT NULL,
  `compacted_context` longblob DEFAULT NULL,
  `context_tokens` bigint(20) DEFAULT NULL,
  `context_window` bigint(20) DEFAULT NULL,
  `token_usage` longtext DEFAULT NULL,
  `status` varchar(191) NOT NULL,
  `output` longtext DEFAULT NULL,
  `created_at` datetime(6) NOT NULL,
  `started_at` datetime(6) DEFAULT NULL,
  `updated_at` datetime(6) NOT NULL,
  `reverted_at` datetime(6) DEFAULT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_turns_session` (`session_id`,`sequence`),
  KEY `idx_runs_session_status_sequence` (`session_id`,`status`,`sequence`),
  KEY `idx_runs_retries` (`session_id`,`sequence`),
  KEY `idx_runs_queue` (`status`,`created_at`),
  KEY `owner_id` (`owner_id`,`session_id`),
  KEY `idx_runs_started_session_sequence` (`session_id`,`sequence`),
  KEY `idx_runs_visible_transcript` (`session_id`,`owner_id`,`sequence` DESC,`id`),
  CONSTRAINT `runs_ibfk_1` FOREIGN KEY (`owner_id`, `session_id`) REFERENCES `agent_sessions` (`owner_id`, `id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `run_attachments` (
  `turn_id` varchar(191) NOT NULL,
  `position` int(11) NOT NULL,
  `content` longblob NOT NULL,
  PRIMARY KEY (`turn_id`,`position`),
  CONSTRAINT `run_attachments_ibfk_1` FOREIGN KEY (`turn_id`) REFERENCES `runs` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `project_workspace_roots` (
  `owner_id` varchar(191) NOT NULL,
  `project_id` varchar(191) NOT NULL,
  `root` text NOT NULL,
  `project_ref` varchar(191) GENERATED ALWAYS AS (nullif(`project_id`,'')) STORED,
  PRIMARY KEY (`owner_id`,`project_id`),
  KEY `owner_id` (`owner_id`,`project_ref`),
  CONSTRAINT `project_workspace_roots_ibfk_1` FOREIGN KEY (`owner_id`, `project_ref`) REFERENCES `projects` (`owner_id`, `id`) ON DELETE CASCADE,
  CONSTRAINT `project_workspace_roots_ibfk_2` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `ssh_servers` (
  `owner_id` varchar(191) NOT NULL,
  `id` varchar(191) NOT NULL,
  `name` varchar(191) NOT NULL,
  `address` varchar(191) DEFAULT NULL,
  `user` varchar(191) DEFAULT NULL,
  `host_fingerprint` varchar(191) DEFAULT NULL,
  `template` varchar(191) DEFAULT NULL,
  `private_key` text DEFAULT NULL,
  PRIMARY KEY (`owner_id`,`id`),
  UNIQUE KEY `idx_ssh_servers_owner_name` (`owner_id`,`name`),
  CONSTRAINT `ssh_servers_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `project_sandbox_settings` (
  `owner_id` varchar(191) NOT NULL,
  `project_id` varchar(191) NOT NULL,
  `ssh_server_id` varchar(191) DEFAULT NULL,
  `provider` varchar(191) DEFAULT NULL,
  `template` varchar(191) DEFAULT NULL,
  `timeout_seconds` bigint(20) DEFAULT NULL,
  `on_timeout` varchar(191) DEFAULT NULL,
  `project_ref` varchar(191) GENERATED ALWAYS AS (nullif(`project_id`,'')) STORED,
  PRIMARY KEY (`owner_id`,`project_id`),
  KEY `owner_id` (`owner_id`,`project_ref`),
  CONSTRAINT `project_sandbox_settings_ibfk_1` FOREIGN KEY (`owner_id`, `project_ref`) REFERENCES `projects` (`owner_id`, `id`) ON DELETE CASCADE,
  CONSTRAINT `project_sandbox_settings_ibfk_2` FOREIGN KEY (`owner_id`, `ssh_server_id`) REFERENCES `ssh_servers` (`owner_id`, `id`),
  CONSTRAINT `project_sandbox_settings_ibfk_3` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `e2b_project_workspaces` (
  `owner_id` varchar(191) NOT NULL,
  `project_id` varchar(191) NOT NULL,
  `endpoint` varchar(191) NOT NULL,
  `sandbox_id` varchar(191) NOT NULL,
  `credentials` longblob NOT NULL,
  `project_ref` varchar(191) GENERATED ALWAYS AS (nullif(`project_id`,'')) STORED,
  PRIMARY KEY (`owner_id`,`project_id`,`endpoint`),
  KEY `owner_id` (`owner_id`,`project_ref`),
  CONSTRAINT `e2b_project_workspaces_ibfk_1` FOREIGN KEY (`owner_id`, `project_ref`) REFERENCES `projects` (`owner_id`, `id`) ON DELETE CASCADE,
  CONSTRAINT `e2b_project_workspaces_ibfk_2` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `sandbox_settings` (
  `owner_id` varchar(191) NOT NULL,
  `policy` varchar(191) NOT NULL,
  PRIMARY KEY (`owner_id`),
  CONSTRAINT `sandbox_settings_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `composer_defaults` (
  `owner_id` varchar(191) NOT NULL,
  `model` varchar(191) NOT NULL,
  `permission` varchar(191) NOT NULL,
  `thinking` varchar(191) NOT NULL,
  PRIMARY KEY (`owner_id`),
  CONSTRAINT `composer_defaults_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `mcp_oauth_grants` (
  `owner_id` varchar(191) NOT NULL,
  `server` varchar(191) NOT NULL,
  `grant` longblob NOT NULL,
  PRIMARY KEY (`owner_id`,`server`),
  CONSTRAINT `mcp_oauth_grants_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `account_avatars` (
  `owner_id` varchar(191) NOT NULL,
  `version` varchar(191) DEFAULT NULL,
  `media_type` varchar(191) DEFAULT NULL,
  `data` longblob DEFAULT NULL,
  PRIMARY KEY (`owner_id`),
  CONSTRAINT `account_avatars_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `account_email_challenges` (
  `id` varchar(191) DEFAULT NULL,
  `owner_id` varchar(191) NOT NULL,
  `session_key` varchar(191) DEFAULT NULL,
  `email` varchar(191) DEFAULT NULL,
  `code_hash` varchar(191) DEFAULT NULL,
  `sent_at` datetime(6) DEFAULT NULL,
  `expires_at` datetime(6) DEFAULT NULL,
  `attempts` bigint(20) DEFAULT NULL,
  PRIMARY KEY (`owner_id`),
  KEY `idx_account_email_challenges_expires_at` (`expires_at`),
  CONSTRAINT `account_email_challenges_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `oauth_identities` (
  `issuer` varchar(191) NOT NULL,
  `subject` varchar(191) NOT NULL,
  `owner_id` varchar(191) NOT NULL,
  PRIMARY KEY (`issuer`,`subject`),
  KEY `idx_oauth_identities_owner_id` (`owner_id`),
  CONSTRAINT `oauth_identities_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `login_sessions` (
  `key` varchar(191) NOT NULL,
  `owner_id` varchar(191) NOT NULL,
  `expires_at` datetime(6) NOT NULL,
  `authenticated_at` datetime(6) DEFAULT NULL,
  PRIMARY KEY (`key`),
  KEY `idx_login_sessions_owner_id` (`owner_id`),
  KEY `idx_login_sessions_expires_at` (`expires_at`),
  CONSTRAINT `login_sessions_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `oauth_flows` (
  `key` varchar(191) NOT NULL,
  `nonce` varchar(191) NOT NULL,
  `verifier` varchar(191) NOT NULL,
  `expires_at` datetime(6) NOT NULL,
  `version` varchar(191) DEFAULT NULL,
  `owner_id` varchar(191) DEFAULT NULL,
  `session_key` varchar(191) DEFAULT NULL,
  PRIMARY KEY (`key`),
  KEY `idx_oauth_flows_expires_at` (`expires_at`),
  KEY `idx_oauth_flows_owner_id` (`owner_id`),
  CONSTRAINT `oauth_flows_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `mcp_servers` (
  `owner_id` varchar(191) NOT NULL,
  `name` varchar(191) NOT NULL,
  `url` text NOT NULL,
  `position` int(11) NOT NULL,
  `oauth_client_id` varchar(191) DEFAULT NULL,
  PRIMARY KEY (`owner_id`,`name`),
  UNIQUE KEY `idx_mcp_servers_owner_position` (`owner_id`,`position`),
  CONSTRAINT `mcp_servers_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `mcp_server_secrets` (
  `owner_id` varchar(191) NOT NULL,
  `name` varchar(191) NOT NULL,
  `bearer_token` text NOT NULL,
  `client_secret` text NOT NULL,
  PRIMARY KEY (`owner_id`,`name`),
  CONSTRAINT `mcp_server_secrets_ibfk_1` FOREIGN KEY (`owner_id`, `name`) REFERENCES `mcp_servers` (`owner_id`, `name`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `instance_setting_values` (
  `key` varchar(191) NOT NULL,
  `value` longtext NOT NULL,
  PRIMARY KEY (`key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `instance_setting_secrets` (
  `key` varchar(191) NOT NULL,
  `value` longtext NOT NULL,
  PRIMARY KEY (`key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `model_setting_values` (
  `owner_id` varchar(191) NOT NULL,
  `key` varchar(191) NOT NULL,
  `value` longtext NOT NULL,
  PRIMARY KEY (`owner_id`,`key`),
  CONSTRAINT `model_setting_values_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `model_setting_secrets` (
  `owner_id` varchar(191) NOT NULL,
  `key` varchar(191) NOT NULL,
  `value` longtext NOT NULL,
  PRIMARY KEY (`owner_id`,`key`),
  CONSTRAINT `model_setting_secrets_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `instance_settings_revision` (
  `id` tinyint(4) NOT NULL,
  `revision` bigint(20) NOT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `session_list_revisions` (
  `owner_id` varchar(191) NOT NULL,
  `revision` bigint(20) NOT NULL,
  PRIMARY KEY (`owner_id`),
  CONSTRAINT `session_list_revisions_ibfk_1` FOREIGN KEY (`owner_id`) REFERENCES `users` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

INSERT INTO instance_settings_revision (id, revision) VALUES (1, 0)
ON DUPLICATE KEY UPDATE id = id;
