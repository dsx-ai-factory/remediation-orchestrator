{
  "DCGM Diagnostic": {
    "test_categories": [
      {"category": "Fake deployment", "tests": []},
      {"category": "Fake integration", "tests": []},
      {"category": "Fake hardware", "tests": [{"name": "Fake warning test", "results": [{
        "status": "Fail",
        "entity_group": "GPU",
        "entity_id": 0,
        "warnings": [{"warning": "synthetic warning", "error_severity": 1, "error_id": 7, "error_category": 2}]
      }]}]},
      {"category": "Fake stress", "tests": []}
    ]
  }
}
