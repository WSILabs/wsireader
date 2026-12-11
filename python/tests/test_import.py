def test_import_and_version():
    import wsireader
    assert isinstance(wsireader.__version__, str)
    assert wsireader.__version__
