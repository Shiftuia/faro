-- Events earlier releases stored that today's published event contract refuses: every config.applied recorded before
-- v0.58 holds a config snapshot whose roles is the old map of role bridges, and the oldest lack capacity and images.
-- No stored row derives today's values, so the payload is kept whole in the contract's unknown form
-- (faro/common.v1#/$defs/unknown_form) instead of being read around by every reader. A payload already in that form,
-- or one today's config.v1 accepts, keeps its bytes, so applying this to its own output changes nothing.
UPDATE events
SET payload_json = json_object('unknown_form', json(payload_json))
WHERE kind = 'config.applied'
  AND json_type(payload_json, '$.unknown_form') IS NULL
  AND (json_type(payload_json, '$.config.roles.rw_allowed') IS NOT 'array'
       OR json_type(payload_json, '$.config.capacity') IS NULL
       OR json_type(payload_json, '$.config.images') IS NULL);
