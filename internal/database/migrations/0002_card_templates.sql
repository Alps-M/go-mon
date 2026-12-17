-- 卡片模板：独立于采集模板的展示定义，可挂载到多台设备复用。
CREATE TABLE card_templates (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text        NOT NULL UNIQUE,
    cards      jsonb       NOT NULL DEFAULT '[]',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE devices ADD COLUMN card_template_id bigint REFERENCES card_templates(id);
