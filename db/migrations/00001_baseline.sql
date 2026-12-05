-- 起点（baseline）: 本番の今の形（ADR 0007）。
--
-- FishingConditionsApp の prisma/migrations の6本（20260102151203 〜 20260923120000）を
-- 日付順に PostgreSQL 17 に当て、pg_dump --schema-only --no-owner --no-privileges で出した
-- ものを goose の書式に整えた。データを直す DML と _prisma_migrations は含めない。
--
-- 本番にはこのファイルを流さず、適用済みとして記録する（docs/goose-adopt-production.md）。

-- +goose Up

CREATE TYPE location_type AS ENUM (
    'SHORE',
    'SURF',
    'PORT',
    'RIVER',
    'LAKE',
    'OFFSHORE',
    'OTHER'
);

CREATE TABLE identities (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    provider character varying(50) NOT NULL,
    provider_id character varying(255) NOT NULL,
    identity_data jsonb,
    last_sign_in_at timestamp(6) with time zone,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE locations (
    id uuid NOT NULL,
    name character varying(200) NOT NULL,
    latitude double precision NOT NULL,
    longitude double precision NOT NULL,
    region character varying(100),
    prefecture character varying(50),
    location_type location_type DEFAULT 'OTHER'::location_type NOT NULL,
    port_id uuid,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE ports (
    id uuid NOT NULL,
    name character varying(100) NOT NULL,
    prefecture_code character varying(10) NOT NULL,
    port_code character varying(10) NOT NULL,
    latitude double precision,
    longitude double precision,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    prefecture_name character varying(50)
);

CREATE TABLE user_favorites (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    location_id uuid NOT NULL,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE user_settings (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    default_location_id uuid,
    notification_enabled boolean DEFAULT true NOT NULL,
    theme character varying(20) DEFAULT 'system'::character varying NOT NULL,
    unit_system character varying(20) DEFAULT 'metric'::character varying NOT NULL,
    preferences jsonb,
    updated_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE users (
    id uuid NOT NULL,
    email character varying(255) NOT NULL,
    password_hash character varying(255),
    name character varying(100),
    avatar_url character varying(500),
    is_sso_user boolean DEFAULT false NOT NULL,
    email_verified_at timestamp(6) with time zone,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE verification_tokens (
    id uuid NOT NULL,
    email character varying(255) NOT NULL,
    token character varying(255) NOT NULL,
    expires_at timestamp(6) with time zone NOT NULL,
    created_at timestamp(6) with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);

ALTER TABLE ONLY identities
    ADD CONSTRAINT identities_pkey PRIMARY KEY (id);

ALTER TABLE ONLY locations
    ADD CONSTRAINT locations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY ports
    ADD CONSTRAINT ports_pkey PRIMARY KEY (id);

ALTER TABLE ONLY user_favorites
    ADD CONSTRAINT user_favorites_pkey PRIMARY KEY (id);

ALTER TABLE ONLY user_settings
    ADD CONSTRAINT user_settings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

ALTER TABLE ONLY verification_tokens
    ADD CONSTRAINT verification_tokens_pkey PRIMARY KEY (id);

CREATE UNIQUE INDEX identities_provider_provider_id_key ON identities USING btree (provider, provider_id);

CREATE INDEX identities_user_id_idx ON identities USING btree (user_id);

CREATE UNIQUE INDEX locations_latitude_longitude_key ON locations USING btree (latitude, longitude);

CREATE INDEX locations_prefecture_idx ON locations USING btree (prefecture);

CREATE INDEX ports_prefecture_code_idx ON ports USING btree (prefecture_code);

CREATE UNIQUE INDEX ports_prefecture_code_port_code_key ON ports USING btree (prefecture_code, port_code);

CREATE INDEX user_favorites_user_id_idx ON user_favorites USING btree (user_id);

CREATE UNIQUE INDEX user_favorites_user_id_location_id_key ON user_favorites USING btree (user_id, location_id);

CREATE UNIQUE INDEX user_settings_user_id_key ON user_settings USING btree (user_id);

CREATE UNIQUE INDEX users_email_key ON users USING btree (email);

CREATE INDEX verification_tokens_email_idx ON verification_tokens USING btree (email);

CREATE INDEX verification_tokens_expires_at_idx ON verification_tokens USING btree (expires_at);

CREATE UNIQUE INDEX verification_tokens_token_key ON verification_tokens USING btree (token);

ALTER TABLE ONLY identities
    ADD CONSTRAINT identities_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON UPDATE CASCADE ON DELETE CASCADE;

ALTER TABLE ONLY locations
    ADD CONSTRAINT locations_port_id_fkey FOREIGN KEY (port_id) REFERENCES ports(id) ON UPDATE CASCADE ON DELETE SET NULL;

ALTER TABLE ONLY user_favorites
    ADD CONSTRAINT user_favorites_location_id_fkey FOREIGN KEY (location_id) REFERENCES locations(id) ON UPDATE CASCADE ON DELETE CASCADE;

ALTER TABLE ONLY user_favorites
    ADD CONSTRAINT user_favorites_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON UPDATE CASCADE ON DELETE CASCADE;

ALTER TABLE ONLY user_settings
    ADD CONSTRAINT user_settings_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON UPDATE CASCADE ON DELETE CASCADE;

-- +goose Down
-- 全部の表と型を消す。データがすべて失われるので、本番では絶対に流さない。
-- 手元とテストの使い捨ての DB を空に戻すためだけにある。
DROP TABLE user_settings;
DROP TABLE user_favorites;
DROP TABLE locations;
DROP TABLE ports;
DROP TABLE identities;
DROP TABLE verification_tokens;
DROP TABLE users;
DROP TYPE location_type;
