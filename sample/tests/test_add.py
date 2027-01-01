from unittest import TestCase
from add import add

class TestAddition(TestCase):
    def test_add(self):
        self.assertEqual(add(1, 2), 3)
