-- +goose Up
-- platform_message_id 记录本程序发送成功时平台返回的 PNM 标识，用于按被引用消息 ID 关联本地 local-* 出站记录；
-- reply_to_* 持久化闲鱼引用回复指向的原消息标识与非敏感快照，未引用消息全部保持空串。
ALTER TABLE chat_messages ADD COLUMN platform_message_id VARCHAR(191) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_message_id VARCHAR(191) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_direction VARCHAR(16) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_sender_id VARCHAR(191) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_sender_name VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_message_type VARCHAR(24) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_content VARCHAR(1024) NOT NULL DEFAULT '';
ALTER TABLE chat_messages ADD COLUMN reply_to_item_id VARCHAR(191) NOT NULL DEFAULT '';
CREATE INDEX idx_chat_messages_platform_id ON chat_messages(cookie_id, chat_id, platform_message_id);

-- +goose Down
DROP INDEX idx_chat_messages_platform_id ON chat_messages;
ALTER TABLE chat_messages DROP COLUMN reply_to_item_id;
ALTER TABLE chat_messages DROP COLUMN reply_to_content;
ALTER TABLE chat_messages DROP COLUMN reply_to_message_type;
ALTER TABLE chat_messages DROP COLUMN reply_to_sender_name;
ALTER TABLE chat_messages DROP COLUMN reply_to_sender_id;
ALTER TABLE chat_messages DROP COLUMN reply_to_direction;
ALTER TABLE chat_messages DROP COLUMN reply_to_message_id;
ALTER TABLE chat_messages DROP COLUMN platform_message_id;
