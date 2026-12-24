Feature: A named fault scenario reports what the emulator itself observed
  Scenario: A scenario that blocks a robot and clears it reports the time to recovery
    Given a robot "R1" at x 0
    And an order "o1" from x 0 to x 100
    And a scenario "block-and-clear" that blocks "R1" at 5 seconds and clears it at 15 seconds
    When scenario "block-and-clear" is run and 20 seconds pass
    Then the scenario run is done and passed
    And the blocked fault recovered 10 seconds after it was injected
    And the ground truth names step 1 of scenario "block-and-clear" as the cause of the block of "R1"

  Scenario: A second scenario cannot start while one is running
    Given a robot "R1" at x 0
    And a scenario "block-and-clear" that blocks "R1" at 5 seconds and clears it at 15 seconds
    When scenario "block-and-clear" is run and 1 seconds pass
    Then running scenario "block-and-clear" again is refused as already running
