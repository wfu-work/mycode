from unittest import TestCase

from verify import compatible


class CompatibilityTests(TestCase):
    def test_optional_properties_and_parameters(self):
        compatible(
            {"properties": {"id": {"type": "string"}}},
            {"properties": {"id": {"type": "string"}, "title": {"type": "string"}}},
            "schema",
        )
        compatible({}, {"parameters": [{"in": "query", "name": "tail"}]}, "operation")

    def test_reject_breaking_changes(self):
        for before, after in [
            ({"paths": {"/pair": {"post": {}}}}, {"paths": {}}),
            ({"properties": {"id": {}}}, {"properties": {"name": {}}}),
            ({"type": "string"}, {"type": "number"}),
            ({"enum": ["a", "b"]}, {"enum": ["a"]}),
            ({"required": ["id"]}, {"required": ["id", "name"]}),
            ({}, {"required": ["id"]}),
            ({}, {"parameters": [{"in": "query", "name": "tail", "required": True}]}),
            ({"oneOf": [{"type": "string"}]}, {"oneOf": [{"type": "integer"}]}),
        ]:
            with self.subTest(before=before, after=after):
                with self.assertRaises(ValueError):
                    compatible(before, after, "document")
