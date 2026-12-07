import sys
from pathlib import Path

SIDECAR_DIR = Path(__file__).resolve().parents[2] / "services" / "render-sidecar"
if str(SIDECAR_DIR) not in sys.path:
    sys.path.insert(0, str(SIDECAR_DIR))

from test_server import RenderSidecarProtocolTests  # noqa: E402, F401
