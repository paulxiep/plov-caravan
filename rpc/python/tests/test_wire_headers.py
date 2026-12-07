import pytest

from caravan_rpc._wire import check_interface_header, is_json_content_type


@pytest.mark.parametrize(
    ("header", "valid"),
    [
        ('application/json; profile="a;b"', True),
        (r'Application/JSON; profile="a\";b"; charset=utf-8', True),
        ('application/json; profile="a;b', False),
        ('application/json; profile="a;b"junk', False),
    ],
)
def test_json_media_type_with_quoted_parameters(header: str, valid: bool) -> None:
    assert is_json_content_type(header) is valid


@pytest.mark.parametrize("version", ["01.1.0", "1.01.0", "1.1.00", "+1.1.0", "1.1.+0", "1.1.1\u0662"])
def test_interface_header_requires_canonical_version(version: str) -> None:
    assert check_interface_header(f"Billing@{version}", "Billing", "1.2.0") is not None
    assert check_interface_header("Billing@1.1.0", "Billing", "1.2.0") is None
